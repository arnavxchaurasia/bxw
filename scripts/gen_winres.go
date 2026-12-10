//go:build ignore

// Pure-Go Windows resource & icon generator for bxw.
// Generates internal/osport/assets/bxw.ico and bxw_windows_{amd64,arm64}.syso
// containing RT_ICON, RT_GROUP_ICON, RT_VERSION, and RT_MANIFEST (PerMonitorV2).
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"unicode/utf16"
)

const manifestXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0">
  <assemblyIdentity version="1.0.0.0" processorArchitecture="*" name="bxw" type="win32"/>
  <description>bxw — Browser Assistant</description>
  <application xmlns="urn:schemas-microsoft-com:asm.v3">
    <windowsSettings>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
    </windowsSettings>
  </application>
</assembly>
`

func main() {
	sizes := []int{16, 32, 48, 256}
	pngFrames := make([][]byte, len(sizes))
	for i, sz := range sizes {
		pngFrames[i] = renderIconPNG(sz)
	}

	icoBytes := buildICO(sizes, pngFrames)
	icoPath := filepath.Join("internal", "osport", "assets", "bxw.ico")
	if err := os.MkdirAll(filepath.Dir(icoPath), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(icoPath, icoBytes, 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("wrote %s (%d bytes)\n", icoPath, len(icoBytes))

	grpIcon := buildGroupIcon(sizes, pngFrames)
	verInfo := buildVersionInfo()

	resources := []resEntry{
		{typ: 3, id: 1, data: pngFrames[0]},         // RT_ICON 16x16
		{typ: 3, id: 2, data: pngFrames[1]},         // RT_ICON 32x32
		{typ: 3, id: 3, data: pngFrames[2]},         // RT_ICON 48x48
		{typ: 3, id: 4, data: pngFrames[3]},         // RT_ICON 256x256
		{typ: 14, id: 1, data: grpIcon},             // RT_GROUP_ICON
		{typ: 16, id: 1, data: verInfo},             // RT_VERSION
		{typ: 24, id: 1, data: []byte(manifestXML)}, // RT_MANIFEST
	}

	targets := []struct {
		arch    string
		machine uint16
		relType uint16
	}{
		{"amd64", 0x8664, 0x0003}, // IMAGE_REL_AMD64_ADDR32NB
		{"arm64", 0xAA64, 0x0002}, // IMAGE_REL_ARM64_ADDR32NB
	}
	for _, tgt := range targets {
		syso := buildCOFFRsrc(tgt.machine, tgt.relType, resources)
		out := fmt.Sprintf("bxw_windows_%s.syso", tgt.arch)
		if err := os.WriteFile(out, syso, 0o644); err != nil {
			panic(err)
		}
		fmt.Printf("wrote %s (%d bytes)\n", out, len(syso))
	}
}

func renderIconPNG(sz int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, sz, sz))
	fs := float64(sz)
	radius := fs * 0.22
	pad := fs * 0.04

	for y := 0; y < sz; y++ {
		for x := 0; x < sz; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			d := roundedRectSDF(fx-fs/2, fy-fs/2, fs/2-pad, fs/2-pad, radius)
			if d > 0.8 {
				continue
			}
			alpha := 1.0
			if d > -0.8 {
				alpha = clamp01(0.5 - d/1.6)
			}

			// Diagonal gradient #1E1B4B -> #2563EB
			t := clamp01((fx + fy) / (2.0 * fs))
			r := lerp(30, 37, t)
			g := lerp(27, 99, t)
			b := lerp(75, 235, t)

			// Subtle inner highlight ring
			if d > -fs*0.04 && d < 0 {
				r = lerp(r, 147, 0.28)
				g = lerp(g, 197, 0.28)
				b = lerp(b, 253, 0.28)
			}

			// Geometric 'B' + cursor accent in normalized [0..1] coords
			nx, ny := fx/fs, fy/fs
			if inGlyphB(nx, ny) {
				r, g, b = 250, 250, 250
			} else if inAccentDot(nx, ny) {
				r, g, b = 56, 189, 248
			}

			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r),
				G: uint8(g),
				B: uint8(b),
				A: uint8(alpha * 255),
			})
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func inGlyphB(x, y float64) bool {
	// Vertical stem
	if x >= 0.26 && x <= 0.39 && y >= 0.23 && y <= 0.77 {
		return true
	}
	// Top bar & middle bar & bottom bar
	if x >= 0.26 && x <= 0.56 && ((y >= 0.23 && y <= 0.34) || (y >= 0.45 && y <= 0.55) || (y >= 0.66 && y <= 0.77)) {
		return true
	}
	// Top bowl curve
	if dist(x, y, 0.54, 0.39) <= 0.16 && dist(x, y, 0.54, 0.39) >= 0.05 && x >= 0.50 {
		return true
	}
	// Bottom bowl curve
	if dist(x, y, 0.56, 0.61) <= 0.16 && dist(x, y, 0.56, 0.61) >= 0.05 && x >= 0.50 {
		return true
	}
	return false
}

func inAccentDot(x, y float64) bool {
	// Crisp cyan pointer/status dot at bottom-right
	return dist(x, y, 0.76, 0.74) <= 0.075
}

func dist(x1, y1, x2, y2 float64) float64 {
	return math.Hypot(x1-x2, y1-y2)
}

func roundedRectSDF(px, py, bx, by, r float64) float64 {
	qx := math.Abs(px) - bx + r
	qy := math.Abs(py) - by + r
	return math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - r
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }
func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func buildICO(sizes []int, frames [][]byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(sizes)))

	offset := uint32(6 + 16*len(sizes))
	for i, sz := range sizes {
		w := byte(sz)
		if sz >= 256 {
			w = 0
		}
		buf.WriteByte(w)
		buf.WriteByte(w)
		buf.WriteByte(0)
		buf.WriteByte(0)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(frames[i])))
		_ = binary.Write(&buf, binary.LittleEndian, offset)
		offset += uint32(len(frames[i]))
	}
	for _, f := range frames {
		buf.Write(f)
	}
	return buf.Bytes()
}

func buildGroupIcon(sizes []int, frames [][]byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(len(sizes)))
	for i, sz := range sizes {
		w := byte(sz)
		if sz >= 256 {
			w = 0
		}
		buf.WriteByte(w)
		buf.WriteByte(w)
		buf.WriteByte(0)
		buf.WriteByte(0)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(32))
		_ = binary.Write(&buf, binary.LittleEndian, uint32(len(frames[i])))
		_ = binary.Write(&buf, binary.LittleEndian, uint16(i+1))
	}
	return buf.Bytes()
}

func utf16z(s string) []byte {
	u := utf16.Encode([]rune(s + "\x00"))
	var b bytes.Buffer
	for _, c := range u {
		_ = binary.Write(&b, binary.LittleEndian, c)
	}
	return b.Bytes()
}

func align4(buf *bytes.Buffer) {
	for buf.Len()%4 != 0 {
		buf.WriteByte(0)
	}
}

func verBlock(key string, wType uint16, val []byte, children ...[]byte) []byte {
	var body bytes.Buffer
	body.Write(utf16z(key))
	align4(&body)
	if len(val) > 0 {
		body.Write(val)
		align4(&body)
	}
	for _, ch := range children {
		body.Write(ch)
		align4(&body)
	}
	var out bytes.Buffer
	totalLen := uint16(6 + body.Len())
	valLen := uint16(len(val))
	if wType == 1 {
		valLen = uint16(len(val) / 2)
	}
	_ = binary.Write(&out, binary.LittleEndian, totalLen)
	_ = binary.Write(&out, binary.LittleEndian, valLen)
	_ = binary.Write(&out, binary.LittleEndian, wType)
	out.Write(body.Bytes())
	return out.Bytes()
}

func buildVersionInfo() []byte {
	var fixed bytes.Buffer
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0xFEEF04BD)) // dwSignature
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00010000)) // dwStrucVersion
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00010000)) // dwFileVersionMS
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00000000)) // dwFileVersionLS
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00010000)) // dwProductVersionMS
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00000000)) // dwProductVersionLS
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x0000003F)) // dwFileFlagsMask
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0))          // dwFileFlags
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0x00040004)) // VOS_NT_WINDOWS32
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(1))          // VFT_APP
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0))
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0))
	_ = binary.Write(&fixed, binary.LittleEndian, uint32(0))

	strPair := func(k, v string) []byte {
		return verBlock(k, 1, utf16z(v))
	}
	strTable := verBlock("040904b0", 1, nil,
		strPair("FileDescription", "bxw — Browser Assistant"),
		strPair("ProductName", "bxw"),
		strPair("FileVersion", "1.0.0.0"),
		strPair("ProductVersion", "1.0.0.0"),
		strPair("OriginalFilename", "bxw.exe"),
	)
	sfi := verBlock("StringFileInfo", 1, nil, strTable)

	var trans bytes.Buffer
	_ = binary.Write(&trans, binary.LittleEndian, uint16(0x0409))
	_ = binary.Write(&trans, binary.LittleEndian, uint16(0x04B0))
	vfi := verBlock("VarFileInfo", 1, nil, verBlock("Translation", 0, trans.Bytes()))

	return verBlock("VS_VERSION_INFO", 0, fixed.Bytes(), sfi, vfi)
}

type resEntry struct {
	typ  uint16
	id   uint16
	data []byte
}

func buildCOFFRsrc(machine, relType uint16, entries []resEntry) []byte {
	// Group entries by type (entries must be sorted by typ, then id)
	type typeGroup struct {
		typ   uint16
		items []resEntry
	}
	var groups []typeGroup
	for _, e := range entries {
		if len(groups) == 0 || groups[len(groups)-1].typ != e.typ {
			groups = append(groups, typeGroup{typ: e.typ, items: []resEntry{e}})
		} else {
			groups[len(groups)-1].items = append(groups[len(groups)-1].items, e)
		}
	}

	// Layout .rsrc section:
	// [Root Dir (16 + 8*len(groups))]
	// [Type Dirs (for each group: 16 + 8*len(items))]
	// [Lang Dirs (for each item: 16 + 8*1)]
	// [Data Entries (for each item: 16 bytes, DataRVA relocated)]
	// [Raw Data (4-byte aligned)]
	var rsrc bytes.Buffer
	writeDir := func(nID uint16) {
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // Characteristics
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0)) // TimeDateStamp
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MajorVersion
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // MinorVersion
		_ = binary.Write(&rsrc, binary.LittleEndian, uint16(0)) // NumberOfNamedEntries
		_ = binary.Write(&rsrc, binary.LittleEndian, nID)       // NumberOfIdEntries
	}

	rootSize := uint32(16 + 8*len(groups))
	typeDirOffsets := make([]uint32, len(groups))
	cur := rootSize
	for i, g := range groups {
		typeDirOffsets[i] = cur
		cur += uint32(16 + 8*len(g.items))
	}

	totalItems := len(entries)
	langDirOffsets := make([]uint32, totalItems)
	for i := 0; i < totalItems; i++ {
		langDirOffsets[i] = cur
		cur += 24
	}

	dataEntryOffsets := make([]uint32, totalItems)
	for i := 0; i < totalItems; i++ {
		dataEntryOffsets[i] = cur
		cur += 16
	}

	// Write Root Dir
	writeDir(uint16(len(groups)))
	for i, g := range groups {
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(g.typ))
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0x80000000|typeDirOffsets[i]))
	}

	// Write Type Dirs
	itemIdx := 0
	for _, g := range groups {
		writeDir(uint16(len(g.items)))
		for _, it := range g.items {
			_ = binary.Write(&rsrc, binary.LittleEndian, uint32(it.id))
			_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0x80000000|langDirOffsets[itemIdx]))
			itemIdx++
		}
	}

	// Write Lang Dirs (lang=1033 en-US)
	for i := 0; i < totalItems; i++ {
		writeDir(1)
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0x0409))
		_ = binary.Write(&rsrc, binary.LittleEndian, dataEntryOffsets[i])
	}

	// Reserve Data Entries and record relocations
	dataOffsets := make([]uint32, totalItems)
	dataStart := cur
	for i, e := range entries {
		dataOffsets[i] = dataStart
		dataStart += uint32((len(e.data) + 3) &^ 3)
	}
	for i, e := range entries {
		_ = binary.Write(&rsrc, binary.LittleEndian, dataOffsets[i])      // OffsetToData (relocated)
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(len(e.data))) // Size
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))           // CodePage
		_ = binary.Write(&rsrc, binary.LittleEndian, uint32(0))           // Reserved
	}

	// Write Raw Data
	for _, e := range entries {
		rsrc.Write(e.data)
		align4(&rsrc)
	}

	// Build COFF file:
	// FileHeader (20) + SectionHeader (40) + rsrc + relocs + symtab (18) + strtab (4)
	rsrcBytes := rsrc.Bytes()
	rawOffset := uint32(20 + 40)
	relocOffset := rawOffset + uint32(len(rsrcBytes))
	symOffset := relocOffset + uint32(10*totalItems)

	var out bytes.Buffer
	// IMAGE_FILE_HEADER
	_ = binary.Write(&out, binary.LittleEndian, machine)
	_ = binary.Write(&out, binary.LittleEndian, uint16(1))      // NumberOfSections
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))      // TimeDateStamp
	_ = binary.Write(&out, binary.LittleEndian, symOffset)      // PointerToSymbolTable
	_ = binary.Write(&out, binary.LittleEndian, uint32(1))      // NumberOfSymbols
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))      // SizeOfOptionalHeader
	_ = binary.Write(&out, binary.LittleEndian, uint16(0x0100)) // IMAGE_FILE_32BIT_MACHINE

	// IMAGE_SECTION_HEADER (.rsrc)
	var secName [8]byte
	copy(secName[:], ".rsrc")
	out.Write(secName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))              // VirtualSize
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))              // VirtualAddress
	_ = binary.Write(&out, binary.LittleEndian, uint32(len(rsrcBytes))) // SizeOfRawData
	_ = binary.Write(&out, binary.LittleEndian, rawOffset)              // PointerToRawData
	_ = binary.Write(&out, binary.LittleEndian, relocOffset)            // PointerToRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint32(0))              // PointerToLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint16(totalItems))     // NumberOfRelocations
	_ = binary.Write(&out, binary.LittleEndian, uint16(0))              // NumberOfLinenumbers
	_ = binary.Write(&out, binary.LittleEndian, uint32(0x40000040))     // INITIALIZED_DATA | MEM_READ

	out.Write(rsrcBytes)

	// Relocations (each DataEntry's OffsetToData field at dataEntryOffsets[i])
	for i := 0; i < totalItems; i++ {
		_ = binary.Write(&out, binary.LittleEndian, dataEntryOffsets[i]) // VirtualAddress
		_ = binary.Write(&out, binary.LittleEndian, uint32(0))           // SymbolTableIndex (.rsrc)
		_ = binary.Write(&out, binary.LittleEndian, relType)             // Type
	}

	// Symbol table: 1 symbol ".rsrc" section symbol
	out.Write(secName[:])
	_ = binary.Write(&out, binary.LittleEndian, uint32(0)) // Value
	_ = binary.Write(&out, binary.LittleEndian, int16(1))  // SectionNumber = 1
	_ = binary.Write(&out, binary.LittleEndian, uint16(0)) // Type
	out.WriteByte(3)                                       // StorageClass = IMAGE_SYM_CLASS_STATIC
	out.WriteByte(0)                                       // NumberOfAuxSymbols

	// String table (empty, 4-byte length = 4)
	_ = binary.Write(&out, binary.LittleEndian, uint32(4))
	return out.Bytes()
}
