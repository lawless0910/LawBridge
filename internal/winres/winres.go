// Package winres writes Windows resource object files (.syso) holding an
// application icon and manifest. The Go linker embeds a package's
// rsrc_windows_<arch>.syso into the .exe, so no resource compiler is needed.
//
// The output is a COFF object with one ".rsrc" section: the resource
// directory tree, data entries (relocated against the section, type
// ADDR32NB) and the data itself.
//
// ICO writes the same icon images as a standalone .ico file.
package winres

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"slices"
)

// Machine is a COFF machine type.
type Machine uint16

// Supported machines.
const (
	AMD64 Machine = 0x8664
	ARM64 Machine = 0xAA64
)

// Resource types and the language used for every entry.
const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtManifest  = 24
	langEnUS    = 0x0409
)

// Resources is what goes into the .syso.
type Resources struct {
	// IconGroupID is the RT_GROUP_ICON ID. Wails loads its window icon
	// from ID 3; Explorer uses the first group for the file icon.
	IconGroupID uint16
	// Icons are the icon images, one per size (1..256 pixels, square).
	Icons []image.Image
	// Manifest is the application manifest XML (RT_MANIFEST ID 1).
	Manifest []byte
}

type leaf struct {
	typ, name uint32
	data      []byte
}

// Syso returns the COFF object for machine m.
func (r Resources) Syso(m Machine) ([]byte, error) {
	var relocType uint16
	switch m {
	case AMD64:
		relocType = 0x0003 // IMAGE_REL_AMD64_ADDR32NB
	case ARM64:
		relocType = 0x0002 // IMAGE_REL_ARM64_ADDR32NB
	default:
		return nil, fmt.Errorf("winres: unsupported machine %#x", m)
	}
	leaves, err := r.leaves()
	if err != nil {
		return nil, err
	}
	section, relocs := buildSection(leaves)

	const fileHeaderSize, sectionHeaderSize = 20, 40
	rawOff := fileHeaderSize + sectionHeaderSize
	relocOff := rawOff + len(section)
	symOff := relocOff + 10*len(relocs)

	var b bytes.Buffer
	le := binary.LittleEndian
	w16 := func(v uint16) { binary.Write(&b, le, v) }
	w32 := func(v uint32) { binary.Write(&b, le, v) }

	// IMAGE_FILE_HEADER
	w16(uint16(m))
	w16(1)              // NumberOfSections
	w32(0)              // TimeDateStamp: 0 keeps builds reproducible
	w32(uint32(symOff)) // PointerToSymbolTable
	w32(1)              // NumberOfSymbols
	w16(0)              // SizeOfOptionalHeader
	w16(0x0004)         // IMAGE_FILE_LINE_NUMS_STRIPPED, as windres emits

	// IMAGE_SECTION_HEADER
	b.WriteString(".rsrc\x00\x00\x00")
	w32(0) // VirtualSize
	w32(0) // VirtualAddress
	w32(uint32(len(section)))
	w32(uint32(rawOff))
	w32(uint32(relocOff))
	w32(0) // PointerToLinenumbers
	w16(uint16(len(relocs)))
	w16(0)          // NumberOfLinenumbers
	w32(0x40000040) // IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ

	b.Write(section)

	// IMAGE_RELOCATION: each data entry's OffsetToData becomes an RVA.
	for _, off := range relocs {
		w32(uint32(off)) // VirtualAddress (offset in section)
		w32(0)           // SymbolTableIndex: the .rsrc section symbol
		w16(relocType)
	}

	// Symbol table: the section symbol.
	b.WriteString(".rsrc\x00\x00\x00")
	w32(0)         // Value
	w16(1)         // SectionNumber
	w16(0)         // Type
	b.WriteByte(3) // IMAGE_SYM_CLASS_STATIC
	b.WriteByte(0) // NumberOfAuxSymbols

	w32(4) // empty string table
	return b.Bytes(), nil
}

func (r Resources) leaves() ([]leaf, error) {
	var out []leaf
	if len(r.Icons) > 0 {
		if r.IconGroupID == 0 {
			return nil, errors.New("winres: IconGroupID is required with icons")
		}
		var group bytes.Buffer
		writeIconDirHeader(&group, len(r.Icons))
		for i, img := range r.Icons {
			data, err := encodeIconImage(img)
			if err != nil {
				return nil, err
			}
			writeIconDirEntry(&group, img, len(data))
			binary.Write(&group, binary.LittleEndian, uint16(i+1)) // RT_ICON ID
			out = append(out, leaf{typ: rtIcon, name: uint32(i + 1), data: data})
		}
		out = append(out, leaf{typ: rtGroupIcon, name: uint32(r.IconGroupID), data: group.Bytes()})
	}
	if len(r.Manifest) > 0 {
		out = append(out, leaf{typ: rtManifest, name: 1, data: r.Manifest})
	}
	if len(out) == 0 {
		return nil, errors.New("winres: nothing to write")
	}
	return out, nil
}

// ICO returns an .ico file holding images, one per size (1..256 pixels,
// square), encoded as in Syso.
func ICO(images []image.Image) ([]byte, error) {
	if len(images) == 0 {
		return nil, errors.New("winres: no icon images")
	}
	var head, body bytes.Buffer
	writeIconDirHeader(&head, len(images))
	dataStart := 6 + 16*len(images)
	for _, img := range images {
		data, err := encodeIconImage(img)
		if err != nil {
			return nil, err
		}
		writeIconDirEntry(&head, img, len(data))
		binary.Write(&head, binary.LittleEndian, uint32(dataStart+body.Len())) // image offset
		body.Write(data)
	}
	head.Write(body.Bytes())
	return head.Bytes(), nil
}

// writeIconDirHeader writes the ICONDIR header shared by .ico files and
// RT_GROUP_ICON resources.
func writeIconDirHeader(b *bytes.Buffer, count int) {
	binary.Write(b, binary.LittleEndian, [3]uint16{0, 1, uint16(count)}) // reserved, type=icon, count
}

// writeIconDirEntry writes the fields that .ico entries and RT_GROUP_ICON
// entries share. The caller adds the last field: a uint32 file offset in an
// .ico, a uint16 RT_ICON ID in a group.
func writeIconDirEntry(b *bytes.Buffer, img image.Image, dataLen int) {
	dim := byte(img.Bounds().Dx())
	if img.Bounds().Dx() >= 256 {
		dim = 0 // 0 means 256
	}
	le := binary.LittleEndian
	b.Write([]byte{dim, dim, 0, 0}) // width, height, colors, reserved
	binary.Write(b, le, uint16(1))  // planes
	binary.Write(b, le, uint16(32)) // bit count
	binary.Write(b, le, uint32(dataLen))
}

// encodeIconImage stores 256px images as PNG and smaller ones as 32-bit
// DIBs, the most compatible choice for every Windows API.
func encodeIconImage(img image.Image) ([]byte, error) {
	bnd := img.Bounds()
	w, h := bnd.Dx(), bnd.Dy()
	if w != h || w < 1 || w > 256 {
		return nil, fmt.Errorf("winres: icon must be square, 1..256 px, got %dx%d", w, h)
	}
	if w == 256 {
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}
	maskStride := (w + 31) / 32 * 4
	var b bytes.Buffer
	le := binary.LittleEndian
	// BITMAPINFOHEADER; height counts the colour and mask halves.
	binary.Write(&b, le, uint32(40))
	binary.Write(&b, le, int32(w))
	binary.Write(&b, le, int32(2*h))
	binary.Write(&b, le, uint16(1))  // planes
	binary.Write(&b, le, uint16(32)) // bpp
	binary.Write(&b, le, uint32(0))  // BI_RGB
	binary.Write(&b, le, uint32(w*h*4+maskStride*h))
	binary.Write(&b, le, [4]uint32{}) // resolution, colours used/important
	mask := make([]byte, maskStride*h)
	for y := h - 1; y >= 0; y-- { // bottom-up
		for x := 0; x < w; x++ {
			r, g, bl, a := img.At(bnd.Min.X+x, bnd.Min.Y+y).RGBA()
			if a == 0 {
				row := h - 1 - y
				mask[row*maskStride+x/8] |= 0x80 >> (x % 8)
				b.Write([]byte{0, 0, 0, 0})
				continue
			}
			// Straight (non-premultiplied) BGRA.
			b.Write([]byte{unpremul(bl, a), unpremul(g, a), unpremul(r, a), byte(a >> 8)})
		}
	}
	b.Write(mask)
	return b.Bytes(), nil
}

func unpremul(c, a uint32) byte {
	return byte((c*0xffff/a + 0x80) >> 8)
}

// buildSection lays out the resource tree and returns it with the offsets
// of the fields that need relocating.
func buildSection(leaves []leaf) ([]byte, []int) {
	var types []uint32
	names := map[uint32][]uint32{}
	data := map[[2]uint32][]byte{}
	for _, l := range leaves {
		if !slices.Contains(types, l.typ) {
			types = append(types, l.typ)
		}
		names[l.typ] = append(names[l.typ], l.name)
		data[[2]uint32{l.typ, l.name}] = l.data
	}
	slices.Sort(types)
	for _, t := range types {
		slices.Sort(names[t])
	}

	dirSize := func(n int) int { return 16 + 8*n }
	off := dirSize(len(types))
	typeOff := map[uint32]int{}
	for _, t := range types {
		typeOff[t] = off
		off += dirSize(len(names[t]))
	}
	nameOff := map[[2]uint32]int{}
	for _, t := range types {
		for _, n := range names[t] {
			nameOff[[2]uint32{t, n}] = off
			off += dirSize(1) // one language
		}
	}
	entryOff := map[[2]uint32]int{}
	for _, t := range types {
		for _, n := range names[t] {
			entryOff[[2]uint32{t, n}] = off
			off += 16
		}
	}
	dataOff := map[[2]uint32]int{}
	for _, t := range types {
		for _, n := range names[t] {
			off = (off + 7) &^ 7
			k := [2]uint32{t, n}
			dataOff[k] = off
			off += len(data[k])
		}
	}
	buf := make([]byte, (off+7)&^7)
	le := binary.LittleEndian
	putDir := func(at, count int) {
		// Characteristics, TimeDateStamp, versions and named count stay 0.
		le.PutUint16(buf[at+14:], uint16(count))
	}
	putEntry := func(at int, id uint32, target uint32) {
		le.PutUint32(buf[at:], id)
		le.PutUint32(buf[at+4:], target)
	}
	const subdir = 0x80000000

	putDir(0, len(types))
	for i, t := range types {
		putEntry(16+8*i, t, subdir|uint32(typeOff[t]))
		putDir(typeOff[t], len(names[t]))
		for j, n := range names[t] {
			k := [2]uint32{t, n}
			putEntry(typeOff[t]+16+8*j, n, subdir|uint32(nameOff[k]))
			putDir(nameOff[k], 1)
			putEntry(nameOff[k]+16, langEnUS, uint32(entryOff[k]))
		}
	}
	var relocs []int
	for _, t := range types {
		for _, n := range names[t] {
			k := [2]uint32{t, n}
			e := entryOff[k]
			le.PutUint32(buf[e:], uint32(dataOff[k])) // + section RVA via reloc
			le.PutUint32(buf[e+4:], uint32(len(data[k])))
			copy(buf[dataOff[k]:], data[k])
			relocs = append(relocs, e)
		}
	}
	return buf, relocs
}
