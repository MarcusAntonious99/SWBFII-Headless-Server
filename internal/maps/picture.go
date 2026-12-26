package maps

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// Picture is the game's own minimap picture, taken from the owner's files. It
// covers a square seen from above: X grows to the right, Z downwards.
type Picture struct {
	PNG []byte `json:"-"`
	// The square's centre, and half its side in metres. Half is 0 if the map
	// doesn't say; the game then takes the box around all command posts.
	X    float64 `json:"x"`
	Z    float64 `json:"z"`
	Half float64 `json:"half"`
}

var ErrNoPicture = errors.New("the map has no picture")

// ReadPicture finds the picture of m in the game's files or its add-on's.
func ReadPicture(gameData, addonDir string, m Map) (*Picture, error) {
	if !Valid(m.Code) {
		return nil, ErrNoPicture
	}
	roots := [][]string{{gameData}}
	if m.Addon != "" {
		roots = [][]string{{gameData, "addon", m.Addon}, {addonDir, m.Addon}}
	}
	for _, r := range roots {
		path := r[0]
		for _, name := range append(r[1:], "data", "_lvl_pc", m.World[:3], m.World+".lvl") {
			if path != "" {
				path = entry(path, name)
			}
		}
		if path == "" {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return nil, err
		}
		p, err := readPicture(f, st.Size())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
		return p, nil
	}
	return nil, ErrNoPicture
}

// entry finds name in dir whatever its case, as Windows would.
func entry(dir, name string) string {
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		if strings.EqualFold(e.Name(), name) {
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// A level file is a tree of chunks: a tag, the size and the data, each chunk
// starting at a multiple of four.
type chunk struct {
	tag       string
	from, end int64
}

var errStop = errors.New("stop")

// each calls f for the chunks between from and end until f returns an error.
func each(r io.ReaderAt, from, end int64, f func(chunk) error) error {
	var head [8]byte
	for from = (from + 3) &^ 3; from+8 <= end; from = (from + 3) &^ 3 {
		if _, err := r.ReadAt(head[:], from); err != nil {
			return err
		}
		c := chunk{string(head[:4]), from + 8, from + 8 + int64(binary.LittleEndian.Uint32(head[4:]))}
		if c.end > end {
			return fmt.Errorf("chunk %q is cut off", c.tag)
		}
		if err := f(c); err == errStop {
			return nil
		} else if err != nil {
			return err
		}
		from = c.end
	}
	return nil
}

// data reads a small chunk.
func (c chunk) data(r io.ReaderAt) ([]byte, error) {
	if c.end-c.from > 4096 {
		return nil, fmt.Errorf("chunk %q is too big", c.tag)
	}
	b := make([]byte, c.end-c.from)
	_, err := r.ReadAt(b, c.from)
	return b, err
}

func text(b []byte) string {
	s, _, _ := strings.Cut(string(b), "\x00")
	return strings.ToLower(s)
}

func readPicture(r io.ReaderAt, size int64) (*Picture, error) {
	var head [8]byte
	if _, err := r.ReadAt(head[:], 0); err != nil {
		return nil, err
	}
	if string(head[:4]) != "ucfb" {
		return nil, errors.New("not a level file")
	}
	p := &Picture{}
	err := each(r, 8, min(size, 8+int64(binary.LittleEndian.Uint32(head[4:]))), func(c chunk) error {
		var err error
		switch {
		case c.tag == "tex_" && p.PNG == nil:
			err = p.texture(r, c)
		case c.tag == "wrld" && p.Half == 0:
			err = each(r, c.from, c.end, func(c chunk) error {
				if c.tag != "regn" {
					return nil
				}
				return p.region(r, c)
			})
		}
		if err == nil && p.PNG != nil && p.Half != 0 {
			return errStop
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if p.PNG == nil {
		return nil, ErrNoPicture
	}
	return p, nil
}

// texture takes c if it is the map's picture. Every such picture comes in
// 16-bit colour, among other formats.
func (p *Picture) texture(r io.ReaderAt, c chunk) error {
	const r5g6b5 = 0x17
	named := false
	return each(r, c.from, c.end, func(c chunk) error {
		if c.tag == "NAME" {
			b, err := c.data(r)
			if err != nil {
				return err
			}
			if named = strings.HasSuffix(text(b), "_map"); !named {
				return errStop
			}
		}
		if c.tag != "FMT_" || !named {
			return nil
		}
		w, h := 0, 0
		return each(r, c.from, c.end, func(c chunk) error {
			switch c.tag {
			case "INFO":
				b, err := c.data(r)
				if err != nil {
					return err
				}
				if len(b) < 8 || binary.LittleEndian.Uint32(b) != r5g6b5 {
					return errStop
				}
				w, h = int(binary.LittleEndian.Uint16(b[4:])), int(binary.LittleEndian.Uint16(b[6:]))
				if w < 1 || h < 1 || w > 2048 || h > 2048 {
					return fmt.Errorf("odd picture size %dx%d", w, h)
				}
			case "FACE":
				return each(r, c.from, c.end, func(c chunk) error {
					if c.tag != "LVL_" || p.PNG != nil {
						return nil
					}
					return each(r, c.from, c.end, func(c chunk) error {
						if c.tag != "BODY" {
							return nil
						}
						if w == 0 || c.end-c.from < int64(w*h*2) {
							return errors.New("the picture is cut off")
						}
						b := make([]byte, w*h*2)
						if _, err := r.ReadAt(b, c.from); err != nil {
							return err
						}
						return p.encode(b, w, h)
					})
				})
			}
			return nil
		})
	})
}

func (p *Picture) encode(b []byte, w, h int) error {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		v := uint32(binary.LittleEndian.Uint16(b[2*i:]))
		img.SetRGBA(i%w, i/w, color.RGBA{uint8((v >> 11) * 255 / 31), uint8((v >> 5 & 63) * 255 / 63), uint8((v & 31) * 255 / 31), 255})
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return err
	}
	p.PNG = out.Bytes()
	return nil
}

// region takes the square from c if it is the first region named "mapbounds".
func (p *Picture) region(r io.ReaderAt, c chunk) error {
	return each(r, c.from, c.end, func(c chunk) error {
		if c.tag != "INFO" || p.Half != 0 {
			return nil
		}
		name := ""
		var at, size []byte
		err := each(r, c.from, c.end, func(c chunk) error {
			b, err := c.data(r)
			switch c.tag {
			case "NAME":
				name = text(b)
			case "XFRM":
				at = b
			case "SIZE":
				size = b
			}
			return err
		})
		if err != nil || name != "mapbounds" || len(at) < 48 || len(size) < 12 {
			return err
		}
		num := func(b []byte, i int) float64 {
			return float64(math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:])))
		}
		x, z, half := num(at, 9), num(at, 11), max(num(size, 0), num(size, 2))
		if half > 0 && !math.IsInf(x+z+half, 0) && !math.IsNaN(x+z+half) {
			p.X, p.Z, p.Half = x, z, half
		}
		return nil
	})
}
