// Command swbfd is the management service: it runs the game server and serves
// the API and web GUI.
package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"swbf2server/internal/api"
	"swbf2server/internal/backup"
	"swbf2server/internal/server"
	"swbf2server/internal/sim"
	"swbf2server/internal/store"
)

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envBool(key string) bool {
	v, _ := strconv.ParseBool(os.Getenv(key))
	return v
}

// health is the container's health check. It asks the running service, which
// answers 503 once it has given up on restarting the game.
func health() error {
	addr := env("SWBF_LISTEN", ":8080")
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	scheme := "http"
	if envBool("SWBF_HTTPS") {
		scheme = "https"
	}
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	res, err := c.Get(scheme + "://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		return errors.New(res.Status)
	}
	return nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "health" {
		if err := health(); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	data, game := env("SWBF_DATA", "/data"), env("SWBF_GAME", "/game")
	simulate := envBool("SWBF_SIM")
	for _, d := range []string{"", "logs", "backups", "addon", "run"} {
		if err := os.MkdirAll(filepath.Join(data, d), 0o750); err != nil {
			return err
		}
	}
	logs, err := server.NewLogBuffer(filepath.Join(data, "logs", "swbfd.log"))
	if err != nil {
		return err
	}
	log.SetOutput(logs)

	st, err := store.Open(filepath.Join(data, "swbf.db"))
	if err != nil {
		return err
	}
	defer st.Close()

	cfg := server.Config{Store: st}
	if simulate {
		log.Print("SWBF_SIM is set: running a simulated game server with made-up players")
		cfg.Launcher = server.SimLauncher{Options: sim.Options{LoadTime: 3 * time.Second, MatchLength: 5 * time.Minute, Bots: true}}
	} else {
		cfg.GameDir, cfg.AddonDir = game, filepath.Join(data, "addon")
		cfg.Launcher = server.WineLauncher{
			GameDir: game, AddonDir: cfg.AddonDir, RunDir: filepath.Join(data, "run"),
			Prefix: env("WINEPREFIX", filepath.Join(data, "wine")),
			Plugin: env("SWBF_PLUGIN", "/opt/swbf/dinput8.dll"), Wine: env("SWBF_WINE", "wine"),
			Extra: strings.Fields(os.Getenv("SWBF_EXTRA_ARGS")), AnyBuild: envBool("SWBF_ANY_BUILD"),
		}
	}
	srv, err := server.New(cfg)
	if err != nil {
		return err
	}
	backups := &backup.Dir{Path: filepath.Join(data, "backups"), Store: st, Keep: 14}

	cert, err := certificate(filepath.Join(data, "tls"))
	if err != nil {
		return err
	}
	a := &api.API{Store: st, Server: srv, Logs: logs, Backups: backups, AllowPublic: envBool("SWBF_ALLOW_PUBLIC"),
		Secure: cert != nil, Simulated: simulate}
	hs := &http.Server{Handler: a.Handler(), ReadHeaderTimeout: 10 * time.Second, ErrorLog: log.New(logs, "http: ", 0)}
	ln, err := net.Listen("tcp", env("SWBF_LISTEN", ":8080"))
	if err != nil {
		return err
	}
	scheme := "http"
	if cert != nil {
		scheme = "https"
		ln = tls.NewListener(ln, &tls.Config{Certificates: []tls.Certificate{*cert}, NextProtos: []string{"http/1.1"}})
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if n, err := st.CountUsers(); err != nil {
		return err
	} else if n == 0 {
		log.Print("no accounts yet: open the web GUI or run \"swbfctl setup\" to create the admin account")
	}
	go backups.Daily(ctx)
	stopped := make(chan struct{})
	go func() { srv.Run(ctx); close(stopped) }()
	go func() {
		<-stopped
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		hs.Shutdown(c)
	}()
	log.Printf("web GUI and API on %s://%s", scheme, ln.Addr())
	if err := hs.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-stopped
	return nil
}

// certificate returns nil unless SWBF_HTTPS is set. The owner can put their own
// cert.pem and key.pem in dir; otherwise a self-signed pair is made there.
func certificate(dir string) (*tls.Certificate, error) {
	if !envBool("SWBF_HTTPS") {
		return nil, nil
	}
	cp, kp := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if _, err := os.Stat(cp); errors.Is(err, os.ErrNotExist) {
		if err := selfSign(dir, cp, kp); err != nil {
			return nil, fmt.Errorf("create certificate: %w", err)
		}
	}
	c, err := tls.LoadX509KeyPair(cp, kp)
	return &c, err
}

func selfSign(dir, cp, kp string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	host, _ := os.Hostname()
	t := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: "swbf server"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames: []string{"localhost", host},
	}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			t.IPAddresses = append(t.IPAddresses, n.IP)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	if err != nil {
		return err
	}
	kd, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kd}), 0o600); err != nil {
		return err
	}
	return os.WriteFile(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644)
}
