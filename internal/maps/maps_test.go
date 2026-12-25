package maps

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValid(t *testing.T) {
	for _, m := range Stock() {
		if !Valid(m.Code) || m.Era == "" || m.Name == m.World {
			t.Errorf("bad stock map %+v", m)
		}
	}
	for _, bad := range []string{"", "tat2g_con /adminpw x", "tat2", "TAT2g_con", "../x"} {
		if Valid(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestScan(t *testing.T) {
	dir := t.TempDir()
	if Scan(dir, "") != nil {
		t.Fatal("empty dir should give nil")
	}
	put := func(p, s string) {
		os.MkdirAll(filepath.Join(dir, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(dir, p), []byte(s), 0o644)
	}
	put("Data/_LVL_PC/mission.lvl", "ucfb....NAME\x0a\x00\x00\x00tat2g_con\x00\x00\x00NAME....geo1c_ctf\x00junk_con")
	put("addon/ABC/data/_LVL_PC/mission.lvl", "NAME....ABCc_con\x00")
	extra := filepath.Join(t.TempDir(), "addon")
	os.MkdirAll(filepath.Join(extra, "XYZ/data/_LVL_PC"), 0o755)
	os.WriteFile(filepath.Join(extra, "XYZ/data/_LVL_PC/mission.lvl"), []byte("NAME....XYZg_con\x00"), 0o644)
	got := map[string]string{}
	for _, m := range Scan(dir, extra) {
		got[m.Code] = m.Addon
	}
	if len(got) != 4 || got["xyzg_con"] != "XYZ" || got["abcc_con"] != "ABC" || got["tat2g_con"] != "" {
		t.Fatalf("%v", got)
	}
}
