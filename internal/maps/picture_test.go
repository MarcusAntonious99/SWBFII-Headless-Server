package maps

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func pack(tag string, parts ...any) []byte {
	var b bytes.Buffer
	for _, p := range parts {
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
		if s, ok := p.(string); ok {
			p = []byte(s + "\x00")
		}
		binary.Write(&b, binary.LittleEndian, p)
	}
	return append(binary.LittleEndian.AppendUint32([]byte(tag), uint32(b.Len())), b.Bytes()...)
}

func level(region string) []byte {
	tex := func(name string, format uint32) []byte {
		return pack("tex_", pack("NAME", name), pack("INFO", uint32(1)),
			pack("FMT_", pack("INFO", uint32(0x31545844), [4]uint16{2, 1, 1, 1}, uint32(1)), pack("FACE", pack("LVL_", pack("BODY", []byte{9})))),
			pack("FMT_", pack("INFO", format, [4]uint16{2, 1, 1, 1}, uint32(1)),
				pack("FACE", pack("LVL_", pack("INFO", [2]uint32{0, 4}), pack("BODY", [2]uint16{0xF800, 0x001F})))))
	}
	regn := func(name string, x float32) []byte {
		return pack("regn", pack("INFO", pack("TYPE", "box"), pack("NAME", name),
			pack("XFRM", [12]float32{1, 0, 0, 0, 1, 0, 0, 0, 1, x, 5, -12}), pack("SIZE", [3]float32{100, 900, 160})))
	}
	return pack("ucfb", pack("lvl_", [2]uint32{1, 2}), tex("normal", 0x17), tex("Tst1_map", 0x17), tex("late_map", 0x17),
		pack("wrld", pack("NAME", "w"), regn("other", 1), regn(region, 30), regn(region, 77)))
}

func TestReadPicture(t *testing.T) {
	game, extra := t.TempDir(), t.TempDir()
	write := func(b []byte, path ...string) {
		p := filepath.Join(path...)
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(level("MapBounds"), game, "Data", "_LVL_PC", "TST", "Tst1.lvl")
	write(level("none"), extra, "ABC", "data", "_lvl_pc", "ABC", "abc1.lvl")
	p, err := ReadPicture(game, extra, Describe("tst1g_con"))
	if err != nil || p.X != 30 || p.Z != -12 || p.Half != 160 {
		t.Fatalf("%+v %v", p, err)
	}
	img, err := png.Decode(bytes.NewReader(p.PNG))
	if err != nil || img.Bounds().Dx() != 2 {
		t.Fatal(err)
	}
	if r, _, b, _ := img.At(0, 0).RGBA(); r != 0xffff || b != 0 {
		t.Fatal("the first pixel should be red")
	}
	m := Describe("abc1c_ctf")
	m.Addon = "ABC"
	if p, err = ReadPicture(game, extra, m); err != nil || p.Half != 0 {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err = ReadPicture(game, extra, Describe("nop1g_con")); !errors.Is(err, ErrNoPicture) {
		t.Fatal(err)
	}
	// A damaged file gives an error, never a panic.
	b := level("mapbounds")
	for n := range b {
		readPicture(bytes.NewReader(b[:n]), int64(n))
		c := bytes.Clone(b)
		c[n] ^= 0xff
		readPicture(bytes.NewReader(c), int64(len(c)))
	}
}
