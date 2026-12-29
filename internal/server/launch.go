package server

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"swbf2server/internal/sim"
)

// Process is a running game server.
type Process interface {
	Done() <-chan struct{}
	Kill()
}

// Launcher starts game servers: the real one under Wine, or the simulator.
type Launcher interface {
	Prepare() error // whatever takes long, called before every Launch
	Launch(args []string, rconPort int, lanIP, joinFrom string) (Process, error)
}

// SimLauncher runs the simulator inside this process.
type SimLauncher struct {
	Options  sim.Options
	OnLaunch func(*sim.Game)
}

type simProcess struct{ *sim.Game }

func (p simProcess) Kill() { p.Close() }

func (l SimLauncher) Prepare() error { return nil }

func (l SimLauncher) Launch(args []string, port int, _, _ string) (Process, error) {
	g, err := sim.Start(args, fmt.Sprintf("127.0.0.1:%d", port), l.Options)
	if err != nil {
		return nil, err
	}
	if l.OnLaunch != nil {
		l.OnLaunch(g)
	}
	return simProcess{g}, nil
}

// WineLauncher runs the owner's copy of the game. That copy can be mounted
// read-only: the game runs from a folder of links to it, next to our plugin.
type WineLauncher struct {
	GameDir  string // the install folder, holding GameData
	AddonDir string // extra add-on maps, may be missing
	RunDir   string
	Prefix   string // Wine prefix
	Plugin   string // our dinput8.dll
	Wine     string
	Extra    []string // extra switches from the environment
	AnyBuild bool     // skip the check of the game's build
}

const (
	exeName = "BattlefrontII.exe"
	// The plugin works with addresses inside this build only.
	supportedBuild = "9737c82a16369918a67ec33f5e07205e7ff89fd05f556cc79cc11027416e5541"
)

func (l WineLauncher) checkBuild(exe string) error {
	if l.AnyBuild {
		return nil
	}
	f, err := os.Open(exe)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != supportedBuild {
		return fmt.Errorf("this copy of %s is not the supported GOG version 1.1 (its SHA-256 is %s)", exeName, sum)
	}
	return nil
}

// FindGameData accepts the install folder or GameData itself, in any case.
func FindGameData(dir string) (string, error) {
	for _, c := range []string{dir, find(dir, "GameData")} {
		if c != "" && find(c, exeName) != "" {
			return c, nil
		}
	}
	return "", fmt.Errorf("no GameData/%s in %s: put your copy of the game there", exeName, dir)
}

func find(dir, name string) string {
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		if strings.EqualFold(e.Name(), name) {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

func linkAll(src, dst string, skip ...string) error {
	list, err := os.ReadDir(src)
	if err != nil {
		return err
	}
next:
	for _, e := range list {
		for _, s := range skip {
			if strings.EqualFold(s, e.Name()) {
				continue next
			}
		}
		if err := os.Symlink(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

// prepare builds the run folder afresh. Only links and copies live there.
func (l WineLauncher) prepare() (string, error) {
	data, err := FindGameData(l.GameDir)
	if err != nil {
		return "", err
	}
	if data, err = filepath.Abs(data); err != nil {
		return "", err
	}
	if err := l.checkBuild(find(data, exeName)); err != nil {
		return "", err
	}
	run := filepath.Join(l.RunDir, "GameData")
	if err := os.RemoveAll(run); err != nil {
		return "", err
	}
	addon := filepath.Join(run, "addon")
	if err := os.MkdirAll(addon, 0o755); err != nil {
		return "", err
	}
	if err := linkAll(data, run, "addon", "dinput8.dll", exeName); err != nil {
		return "", err
	}
	// A real copy, so the game takes the run folder for its own.
	if err := copyFile(find(data, exeName), filepath.Join(run, exeName)); err != nil {
		return "", err
	}
	if err := copyFile(l.Plugin, filepath.Join(run, "dinput8.dll")); err != nil {
		return "", fmt.Errorf("install plugin: %w", err)
	}
	for _, dir := range []string{l.AddonDir, find(data, "addon")} {
		if dir == "" {
			continue
		}
		if err := linkAll(dir, addon); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return run, nil
}

type wineProcess struct {
	l    WineLauncher
	cmd  *exec.Cmd
	done chan struct{}
}

// env is deliberately small: the game needs nothing of ours, and Wine 9 can
// crash on environments it does not expect.
func (l WineLauncher) env() []string {
	return []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=" + filepath.Dir(l.Prefix), "WINEPREFIX=" + l.Prefix,
		"WINEDLLOVERRIDES=dinput8=n,b;mscoree,mshtml=", "WINEDEBUG=fixme-all"}
}

// Prepare builds the Wine folder on the very first start. It gets its name
// only once it is complete: Wine never repairs one whose making was cut short.
func (l WineLauncher) Prepare() error {
	if _, err := os.Stat(l.Prefix); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	log.Print("preparing Wine for the first start")
	tmp := l
	tmp.Prefix += ".new"
	if err := os.RemoveAll(tmp.Prefix); err != nil {
		return err
	}
	// A file, not a pipe: Wine's helpers would keep a pipe open.
	out, err := os.Create(l.Prefix + ".log")
	if err != nil {
		return err
	}
	defer out.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	for _, c := range [][]string{{l.Wine, "wineboot", "-i"}, {l.Wine + "server", "-w"}} {
		cmd := exec.CommandContext(ctx, c[0], c[1:]...)
		cmd.Env = tmp.env()
		cmd.Stdout, cmd.Stderr = out, out
		if err := cmd.Run(); err != nil {
			k := exec.Command(l.Wine+"server", "-k")
			k.Env = tmp.env()
			k.Run()
			return fmt.Errorf("prepare Wine: %w: %s; see %s", err, refusal(out.Name()), out.Name())
		}
	}
	return os.Rename(tmp.Prefix, l.Prefix)
}

// refusal finds the line in Wine's output that says why it stopped.
func refusal(file string) string {
	b, _ := os.ReadFile(file)
	reason := "no reason given"
	for _, line := range strings.Split(string(b), "\n") {
		if why, ok := strings.CutPrefix(line, "wine: "); ok {
			reason = why // the last one counts
		}
	}
	return reason
}

// mainIP is this machine's address on the network of its default route, or
// empty if that isn't a private one. Dialing UDP sends nothing.
func mainIP() string {
	c, err := net.Dial("udp4", "192.0.2.1:9")
	if err != nil {
		return ""
	}
	defer c.Close()
	if ip := c.LocalAddr().(*net.UDPAddr).IP; ip.IsPrivate() {
		return ip.String()
	}
	return ""
}

func (l WineLauncher) Launch(args []string, port int, lanIP, joinFrom string) (Process, error) {
	run, err := l.prepare()
	if err != nil {
		return nil, err
	}
	if lanIP == "" {
		lanIP = mainIP()
	}
	log.Printf("the game announces the address %s", cmp.Or(lanIP, "it finds itself"))
	pluginLog := filepath.Join(l.RunDir, "plugin.log")
	os.Remove(pluginLog)
	args = append([]string{exeName}, args...)
	cmd := exec.Command(l.Wine, append(args, l.Extra...)...)
	cmd.Dir = run
	cmd.Env = append(l.env(), fmt.Sprintf("SWBF_RCON_PORT=%d", port), "SWBF_LAN_IP="+lanIP, "SWBF_JOIN_FROM="+joinFrom, "SWBF_PLUGIN_LOG="+pluginLog)
	stopRelay := func() {}
	if lanIP != "" {
		if r, err := newRelay(lanIP, searchPort, gamePort); err != nil {
			log.Printf("players whose traffic takes another network, such as Tailscale, can't join: %v", err)
		} else {
			cmd.Env = append(cmd.Env, r.env())
			stopRelay = r.Close
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		stopRelay()
		return nil, err
	}
	go func() {
		sc := bufio.NewScanner(pr)
		for sc.Scan() {
			log.Printf("game: %s", sc.Text())
		}
		io.Copy(io.Discard, pr)
	}()
	p := &wineProcess{l: l, cmd: cmd, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		stopRelay()
		pw.Close()
		// The game hides crashes behind exit code 0; the plugin's log tells more.
		log.Printf("game process ended (%v)", err)
		if b, err := os.ReadFile(pluginLog); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
				log.Printf("plugin: %s", strings.TrimRight(line, "\r"))
			}
		}
		close(p.done)
	}()
	return p, nil
}

func (p *wineProcess) Done() <-chan struct{} { return p.done }

func (p *wineProcess) Kill() {
	syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
	// Windows processes are children of wineserver, not of our command.
	k := exec.Command(p.l.Wine+"server", "-k")
	k.Env = p.l.env()
	k.Run()
}
