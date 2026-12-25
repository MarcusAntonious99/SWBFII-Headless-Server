// Package maps knows which mission codes the game can load, such as
// "tat2g_con": world "tat2", era "g" (Galactic Civil War) and mode "con".
package maps

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type Map struct {
	Code  string `json:"code"`
	World string `json:"world"`
	Name  string `json:"name"`
	Era   string `json:"era"`
	Mode  string `json:"mode"`
	// Addon names the add-on folder a modded map came from.
	Addon string `json:"addon,omitempty"`
}

type world struct{ code, name, modes string }

// The stock list, used until the game files can be scanned. The first group
// of modes is the Galactic Civil War, the second the Clone Wars.
var stock = []world{
	{"cor1", "Coruscant", "con ctf|con ctf"},
	{"dag1", "Dagobah", "con ctf|con ctf"},
	{"dea1", "Death Star", "con 1flag|con 1flag"},
	{"end1", "Endor", "con 1flag hunt|"},
	{"fel1", "Felucia", "con 1flag|con 1flag"},
	{"geo1", "Geonosis", "|con ctf hunt"},
	{"hot1", "Hoth", "con 1flag hunt|"},
	{"kam1", "Kamino", "con 1flag|con 1flag"},
	{"kas2", "Kashyyyk", "con ctf|con ctf hunt"},
	{"mus1", "Mustafar", "con ctf|con ctf"},
	{"myg1", "Mygeeto", "con ctf|con ctf"},
	{"nab2", "Naboo", "con ctf|con ctf hunt"},
	{"pol1", "Polis Massa", "con ctf|con ctf"},
	{"tan1", "Tantive IV", "con 1flag|con 1flag"},
	{"tat2", "Mos Eisley", "con ctf hunt eli|con ctf"},
	{"tat3", "Jabba's Palace", "con 1flag|con 1flag"},
	{"uta1", "Utapau", "con 1flag|con 1flag"},
	{"yav1", "Yavin 4", "con 1flag|con 1flag"},
	{"spa1", "Space Yavin", "ass 1flag|"},
	{"spa3", "Space Kashyyyk", "|ass 1flag"},
	{"spa6", "Space Mygeeto", "|ass 1flag"},
	{"spa7", "Space Felucia", "|ass 1flag"},
	{"spa8", "Space Hoth", "ass 1flag|"},
	{"spa9", "Space Tatooine", "ass 1flag|"},
}

var modeNames = map[string]string{
	"con": "Conquest", "ctf": "Capture the Flag", "1flag": "1-Flag CTF",
	"hunt": "Hunt", "eli": "Hero Assault", "ass": "Assault", "xl": "XL",
}

var (
	codeRE    = regexp.MustCompile(`^[a-z0-9]{3,8}[cg]_[a-z0-9]{2,8}$`)
	missionRE = regexp.MustCompile(`[A-Za-z0-9]{3,8}[cgCG]_(?:con|ctf|1flag|hunt|eli|ass|xl|CON|CTF|1FLAG|HUNT|ELI|ASS|XL)\x00`)
)

// Valid reports whether s has the form of a mission code. It guards the game's
// command line and console as well as catching typing errors.
func Valid(s string) bool { return codeRE.MatchString(s) }

func Describe(code string) Map {
	m := Map{Code: code}
	head, mode, _ := strings.Cut(code, "_")
	if len(head) > 1 {
		m.World = head[:len(head)-1]
		m.Era = map[byte]string{'g': "Galactic Civil War", 'c': "Clone Wars"}[head[len(head)-1]]
	}
	m.Name, m.Mode = m.World, mode
	if n := modeNames[mode]; n != "" {
		m.Mode = n
	}
	for _, w := range stock {
		if w.code == m.World {
			m.Name = w.name
		}
	}
	return m
}

func Stock() []Map {
	var out []Map
	for _, w := range stock {
		gcw, cw, _ := strings.Cut(w.modes, "|")
		for _, mode := range strings.Fields(gcw) {
			out = append(out, Describe(w.code+"g_"+mode))
		}
		for _, mode := range strings.Fields(cw) {
			out = append(out, Describe(w.code+"c_"+mode))
		}
	}
	return out
}

// Scan reads the mission names from the mission.lvl files of the game, its
// add-ons and those in addonDir, which may be missing. It returns nil if there
// is no readable stock mission.lvl.
func Scan(gameData, addonDir string) []Map {
	seen := map[string]Map{}
	scan(gameData, "", seen)
	if addonDir != "" {
		scan(addonDir, "addon", seen)
	}
	return list(seen)
}

// scan adds the maps under root, whose place inside GameData is prefix.
func scan(root, prefix string, seen map[string]Map) {
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		// GameData/data/_lvl_pc and GameData/addon/<name>/data/_lvl_pc
		if d.IsDir() && strings.Count(strings.TrimPrefix(path, root), string(filepath.Separator)) > 5 {
			return fs.SkipDir
		}
		if d.IsDir() || !strings.EqualFold(d.Name(), "mission.lvl") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		parts := strings.Split(filepath.ToSlash(filepath.Join(prefix, rel)), "/")
		addon := ""
		if len(parts) > 1 && strings.EqualFold(parts[0], "addon") {
			addon = parts[1]
		}
		for _, hit := range missionRE.FindAll(b, -1) {
			code := strings.ToLower(string(hit[:len(hit)-1]))
			if _, dup := seen[code]; !dup {
				m := Describe(code)
				m.Addon = addon
				seen[code] = m
			}
		}
		return nil
	})
}

func list(seen map[string]Map) []Map {
	var out []Map
	hasStock := false
	for _, m := range seen {
		out = append(out, m)
		hasStock = hasStock || m.Addon == ""
	}
	if !hasStock {
		return nil
	}
	slices.SortFunc(out, func(a, b Map) int { return strings.Compare(a.Name+a.Code, b.Name+b.Code) })
	return out
}
