package winres

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func testIcon(size int) image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if x > 0 { // first column fully transparent
				img.SetNRGBA(x, y, color.NRGBA{R: 200, G: 100, B: 50, A: 128})
			}
		}
	}
	return img
}

// resourceTree walks the .rsrc section like the Windows loader and returns
// type -> name -> data.
func resourceTree(t *testing.T, sec []byte) map[uint32]map[uint32][]byte {
	t.Helper()
	le := binary.LittleEndian
	entries := func(at int) [][2]uint32 {
		n := int(le.Uint16(sec[at+12:])) + int(le.Uint16(sec[at+14:]))
		var out [][2]uint32
		for i := 0; i < n; i++ {
			e := at + 16 + 8*i
			out = append(out, [2]uint32{le.Uint32(sec[e:]), le.Uint32(sec[e+4:])})
		}
		return out
	}
	out := map[uint32]map[uint32][]byte{}
	for _, te := range entries(0) {
		if te[1]&0x80000000 == 0 {
			t.Fatal("type entry does not point to a directory")
		}
		out[te[0]] = map[uint32][]byte{}
		for _, ne := range entries(int(te[1] &^ 0x80000000)) {
			langs := entries(int(ne[1] &^ 0x80000000))
			if len(langs) != 1 || langs[0][0] != langEnUS || langs[0][1]&0x80000000 != 0 {
				t.Fatalf("bad language level %v", langs)
			}
			de := int(langs[0][1])
			off, size := le.Uint32(sec[de:]), le.Uint32(sec[de+4:])
			out[te[0]][ne[0]] = sec[off : off+size] // offset is section-relative before linking
		}
	}
	return out
}

func TestSyso(t *testing.T) {
	manifest := []byte(`<?xml version="1.0"?><assembly/>`)
	res := Resources{
		IconGroupID: 3,
		Icons:       []image.Image{testIcon(16), testIcon(32), testIcon(256)},
		Manifest:    manifest,
	}
	for _, m := range []Machine{AMD64, ARM64} {
		obj, err := res.Syso(m)
		if err != nil {
			t.Fatal(err)
		}
		f, err := pe.NewFile(bytes.NewReader(obj))
		if err != nil {
			t.Fatalf("debug/pe cannot parse the object: %v", err)
		}
		if f.Machine != uint16(m) || len(f.Sections) != 1 || f.Sections[0].Name != ".rsrc" {
			t.Fatalf("header: machine %#x, sections %d", f.Machine, len(f.Sections))
		}
		if len(f.Symbols) != 1 || f.Symbols[0].Name != ".rsrc" || f.Symbols[0].SectionNumber != 1 {
			t.Fatalf("symbols: %+v", f.Symbols)
		}
		sec := f.Sections[0]
		// 3 icons + 1 group + 1 manifest data entries, each relocated.
		if len(sec.Relocs) != 5 {
			t.Fatalf("relocations: %d", len(sec.Relocs))
		}
		data, err := sec.Data()
		if err != nil {
			t.Fatal(err)
		}
		tree := resourceTree(t, data)
		if !bytes.Equal(tree[rtManifest][1], manifest) {
			t.Fatalf("manifest: %q", tree[rtManifest][1])
		}
		group := tree[rtGroupIcon][3]
		if len(group) != 6+14*3 || binary.LittleEndian.Uint16(group[4:]) != 3 {
			t.Fatalf("group icon dir: % x", group)
		}
		if group[6] != 16 || group[6+14*2] != 0 { // 256 is stored as 0
			t.Fatalf("group sizes: % x", group)
		}
		if _, err := png.Decode(bytes.NewReader(tree[rtIcon][3])); err != nil {
			t.Fatalf("256px icon is not PNG: %v", err)
		}
		dib := tree[rtIcon][1]
		if binary.LittleEndian.Uint32(dib) != 40 || int32(binary.LittleEndian.Uint32(dib[8:])) != 32 {
			t.Fatalf("16px icon is not a DIB with doubled height: % x", dib[:16])
		}
		// 16x16x4 colour bytes + 16 rows x 4 bytes of mask.
		if len(dib) != 40+16*16*4+16*4 {
			t.Fatalf("DIB size %d", len(dib))
		}
		// Transparent first column is set in the AND mask.
		mask := dib[40+16*16*4:]
		if mask[0]&0x80 == 0 || mask[0]&0x40 != 0 {
			t.Fatalf("mask row: % x", mask[:4])
		}
	}
}

func TestICO(t *testing.T) {
	images := []image.Image{testIcon(16), testIcon(48), testIcon(256)}
	ico, err := ICO(images)
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	if le.Uint16(ico) != 0 || le.Uint16(ico[2:]) != 1 || le.Uint16(ico[4:]) != 3 {
		t.Fatalf("ICONDIR: % x", ico[:6])
	}
	// Images follow the directory back to back, in entry order.
	end := 6 + 16*len(images)
	for i, img := range images {
		e := ico[6+16*i:]
		dim := img.Bounds().Dx() % 256 // 256 is stored as 0
		if int(e[0]) != dim || int(e[1]) != dim || le.Uint16(e[4:]) != 1 || le.Uint16(e[6:]) != 32 {
			t.Fatalf("entry %d: % x", i, e[:16])
		}
		want, err := encodeIconImage(img)
		if err != nil {
			t.Fatal(err)
		}
		size, off := int(le.Uint32(e[8:])), int(le.Uint32(e[12:]))
		if off != end || off+size > len(ico) || !bytes.Equal(ico[off:off+size], want) {
			t.Fatalf("entry %d: data at %d+%d, want %d+%d in %d bytes", i, off, size, end, len(want), len(ico))
		}
		end += size
	}
	if end != len(ico) {
		t.Fatalf("data ends at %d, file is %d bytes", end, len(ico))
	}
	big := ico[le.Uint32(ico[6+16*2+12:]):]
	if _, err := png.Decode(bytes.NewReader(big)); err != nil {
		t.Fatalf("256px image is not PNG: %v", err)
	}
}

func TestICORejects(t *testing.T) {
	if _, err := ICO(nil); err == nil {
		t.Error("no images accepted")
	}
	if _, err := ICO([]image.Image{image.NewNRGBA(image.Rect(0, 0, 16, 8))}); err == nil {
		t.Error("non-square image accepted")
	}
}

func TestSysoRejects(t *testing.T) {
	if _, err := (Resources{}).Syso(AMD64); err == nil {
		t.Error("empty resources accepted")
	}
	if _, err := (Resources{Icons: []image.Image{testIcon(16)}}).Syso(AMD64); err == nil {
		t.Error("icons without group ID accepted")
	}
	if _, err := (Resources{IconGroupID: 3, Icons: []image.Image{image.NewNRGBA(image.Rect(0, 0, 16, 8))}}).Syso(AMD64); err == nil {
		t.Error("non-square icon accepted")
	}
	if _, err := (Resources{Manifest: []byte("x")}).Syso(0x14c); err == nil {
		t.Error("unsupported machine accepted")
	}
}
