// Command winres generates a Windows COFF resource object (.syso) containing
// a multi-resolution application icon and VS_VERSION_INFO metadata from a PNG
// icon. Go links any *_windows_<arch>.syso placed in a main package directly
// into the Windows executable, so Explorer and Task Manager display the app
// icon and file properties without requiring external tools such as windres.
package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtVersion   = 16
	langENUS    = 0x0409
)

// iconSizes are embedded in the Windows icon resource so Explorer, Taskbar,
// shortcuts and high-DPI views all have an exact or near-exact bitmap.
var iconSizes = []int{16, 24, 32, 48, 64, 128, 256}

type versionInfo struct {
	FileVersion      string
	ProductVersion   string
	FileDescription  string
	ProductName      string
	OriginalFilename string
	InternalName     string
	LegalCopyright   string
	Numeric          [4]uint16
}

type iconFrame struct {
	size int
	data []byte
}

func main() {
	var (
		iconPath     = flag.String("icon", "Icon.png", "path to the source PNG icon")
		outPath      = flag.String("out", "", "output .syso path (default: rsrc_windows_<arch>.syso)")
		arch         = flag.String("arch", defaultArch(), "target Windows architecture (amd64, arm64, 386)")
		version      = flag.String("version", "dev", "application version string (e.g. v1.0.0)")
		name         = flag.String("name", "Querymark", "Windows ProductName metadata")
		description  = flag.String("description", "Querymark DNS Benchmark", "Windows FileDescription metadata")
		filename     = flag.String("filename", "querymark.exe", "Windows OriginalFilename metadata")
		internalName = flag.String("internal-name", "querymark", "Windows InternalName metadata")
		copyright    = flag.String("copyright", "Licensed under GNU AGPL-3.0", "Windows LegalCopyright metadata")
		windowsOnly  = flag.Bool("windows-only", false, "skip generation when not targeting Windows")
	)
	flag.Parse()

	if *windowsOnly && !targetingWindows() {
		return
	}

	out := *outPath
	if out == "" {
		out = fmt.Sprintf("rsrc_windows_%s.syso", *arch)
	}

	if err := generate(*iconPath, out, *arch, buildVersionInfo(*version, *name, *description, *filename, *internalName, *copyright)); err != nil {
		fmt.Fprintf(os.Stderr, "winres: %v\n", err)
		os.Exit(1)
	}
}

func defaultArch() string {
	if a := os.Getenv("GOARCH"); a != "" {
		return a
	}
	return runtime.GOARCH
}

func targetingWindows() bool {
	if goos := os.Getenv("GOOS"); goos != "" {
		return goos == "windows"
	}
	return runtime.GOOS == "windows"
}

func generate(iconPath, outPath, arch string, vi versionInfo) error {
	src, err := loadPNG(iconPath)
	if err != nil {
		return err
	}

	frames, err := buildIconFrames(src, iconSizes)
	if err != nil {
		return err
	}

	var items []resourceItem
	for i, f := range frames {
		items = append(items, resourceItem{
			typeID: rtIcon,
			nameID: uint32(i + 1),
			langID: langENUS,
			data:   f.data,
		})
	}
	items = append(items,
		resourceItem{
			typeID: rtGroupIcon,
			nameID: 1,
			langID: langENUS,
			data:   encodeGroupIcon(frames),
		},
		resourceItem{
			typeID: rtVersion,
			nameID: 1,
			langID: langENUS,
			data:   encodeVersionInfo(vi),
		},
	)

	obj, err := buildCOFF(arch, items)
	if err != nil {
		return err
	}

	if dir := filepath.Dir(outPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create output directory: %w", err)
		}
	}
	if err := os.WriteFile(outPath, obj, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outPath, err)
	}
	return nil
}

func loadPNG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open icon %s: %w", path, err)
	}
	defer f.Close()

	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("decode PNG %s: %w", path, err)
	}
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil, fmt.Errorf("icon %s has empty bounds %v", path, b)
	}
	return img, nil
}

func buildIconFrames(src image.Image, sizes []int) ([]iconFrame, error) {
	lin := toLinearPremul(src)
	frames := make([]iconFrame, 0, len(sizes))
	for _, size := range sizes {
		if size <= 0 || size > 256 {
			return nil, fmt.Errorf("unsupported icon size %d (must be 1..256)", size)
		}
		img := resizeArea(lin, size, size)
		var (
			data []byte
			err  error
		)
		if size == 256 {
			data, err = encodePNGFrame(img)
		} else {
			data = encodeDIBFrame(img)
		}
		if err != nil {
			return nil, fmt.Errorf("encode %dx%d icon frame: %w", size, size, err)
		}
		frames = append(frames, iconFrame{size: size, data: data})
	}
	return frames, nil
}

type linearPremul struct {
	w, h int
	pix  [][4]float64 // premultiplied linear R, G, B, and straight A in [0, 1]
}

func toLinearPremul(src image.Image) *linearPremul {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := &linearPremul{w: w, h: h, pix: make([][4]float64, w*h)}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			a := float64(c.A) / 255.0
			r := srgbToLinear(float64(c.R)/255.0) * a
			g := srgbToLinear(float64(c.G)/255.0) * a
			bl := srgbToLinear(float64(c.B)/255.0) * a
			out.pix[y*w+x] = [4]float64{r, g, bl, a}
		}
	}
	return out
}

// resizeArea performs exact area-averaging resampling in premultiplied linear
// light, avoiding dark fringes along rounded transparent icon corners and
// aliasing artifacts when downscaling 512px artwork down to 16px.
func resizeArea(src *linearPremul, dstW, dstH int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, dstW, dstH))
	scaleX := float64(src.w) / float64(dstW)
	scaleY := float64(src.h) / float64(dstH)

	for dy := 0; dy < dstH; dy++ {
		sy0 := float64(dy) * scaleY
		sy1 := float64(dy+1) * scaleY
		iy0 := int(math.Floor(sy0))
		iy1 := int(math.Ceil(sy1))
		if iy1 > src.h {
			iy1 = src.h
		}

		for dx := 0; dx < dstW; dx++ {
			sx0 := float64(dx) * scaleX
			sx1 := float64(dx+1) * scaleX
			ix0 := int(math.Floor(sx0))
			ix1 := int(math.Ceil(sx1))
			if ix1 > src.w {
				ix1 = src.w
			}

			var sumR, sumG, sumB, sumA, sumW float64
			for sy := iy0; sy < iy1; sy++ {
				wy := math.Min(sy1, float64(sy+1)) - math.Max(sy0, float64(sy))
				if wy <= 0 {
					continue
				}
				row := sy * src.w
				for sx := ix0; sx < ix1; sx++ {
					wx := math.Min(sx1, float64(sx+1)) - math.Max(sx0, float64(sx))
					if wx <= 0 {
						continue
					}
					w := wx * wy
					p := src.pix[row+sx]
					sumR += p[0] * w
					sumG += p[1] * w
					sumB += p[2] * w
					sumA += p[3] * w
					sumW += w
				}
			}

			var out color.NRGBA
			if sumW > 0 {
				a := sumA / sumW
				if a > 1e-6 {
					r := linearToSRGB((sumR / sumW) / a)
					g := linearToSRGB((sumG / sumW) / a)
					bl := linearToSRGB((sumB / sumW) / a)
					out = color.NRGBA{
						R: floatToByte(r),
						G: floatToByte(g),
						B: floatToByte(bl),
						A: floatToByte(a),
					}
				}
			}
			dst.SetNRGBA(dx, dy, out)
		}
	}
	return dst
}

func srgbToLinear(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

func linearToSRGB(c float64) float64 {
	if c <= 0 {
		return 0
	}
	if c >= 1 {
		return 1
	}
	if c <= 0.0031308 {
		return 12.92 * c
	}
	return 1.055*math.Pow(c, 1.0/2.4) - 0.055
}

func floatToByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 255
	}
	return uint8(math.Round(v * 255.0))
}

func encodePNGFrame(img *image.NRGBA) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// encodeDIBFrame encodes a 32-bit BGRA BITMAPINFOHEADER + bottom-up pixel
// array + 1-bit AND mask for Windows RT_ICON compatibility across all shell
// and Win32 icon APIs.
func encodeDIBFrame(img *image.NRGBA) []byte {
	w := img.Bounds().Dx()
	h := img.Bounds().Dy()
	andRowBytes := ((w + 31) / 32) * 4
	xorBytes := w * h * 4
	andBytes := andRowBytes * h

	buf := make([]byte, 40+xorBytes+andBytes)
	le := binary.LittleEndian

	// BITMAPINFOHEADER
	le.PutUint32(buf[0:4], 40)
	le.PutUint32(buf[4:8], uint32(w))
	le.PutUint32(buf[8:12], uint32(h*2)) // XOR + AND mask height
	le.PutUint16(buf[12:14], 1)          // planes
	le.PutUint16(buf[14:16], 32)         // bit count
	le.PutUint32(buf[16:20], 0)          // BI_RGB
	le.PutUint32(buf[20:24], uint32(xorBytes+andBytes))

	xorOff := 40
	andOff := 40 + xorBytes
	for y := 0; y < h; y++ {
		srcY := h - 1 - y // bottom-up DIB order
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, srcY)
			p := xorOff + (y*w+x)*4
			if c.A == 0 {
				// Keep transparent pixels clean zeroed BGRA and mark AND mask.
				buf[andOff+y*andRowBytes+x/8] |= 1 << (7 - uint(x%8))
			} else {
				buf[p+0] = c.B
				buf[p+1] = c.G
				buf[p+2] = c.R
				buf[p+3] = c.A
			}
		}
	}
	return buf
}

func encodeGroupIcon(frames []iconFrame) []byte {
	buf := make([]byte, 6+len(frames)*14)
	le := binary.LittleEndian
	le.PutUint16(buf[0:2], 0)                   // reserved
	le.PutUint16(buf[2:4], 1)                   // type = icon
	le.PutUint16(buf[4:6], uint16(len(frames))) // count

	for i, f := range frames {
		off := 6 + i*14
		dim := uint8(f.size)
		if f.size == 256 {
			dim = 0
		}
		buf[off+0] = dim // width
		buf[off+1] = dim // height
		buf[off+2] = 0   // color count
		buf[off+3] = 0   // reserved
		le.PutUint16(buf[off+4:off+6], 1)
		le.PutUint16(buf[off+6:off+8], 32)
		le.PutUint32(buf[off+8:off+12], uint32(len(f.data)))
		le.PutUint16(buf[off+12:off+14], uint16(i+1))
	}
	return buf
}

func buildVersionInfo(version, name, description, filename, internalName, copyright string) versionInfo {
	nums, display := parseVersion(version)
	return versionInfo{
		FileVersion:      display,
		ProductVersion:   display,
		FileDescription:  description,
		ProductName:      name,
		OriginalFilename: filename,
		InternalName:     internalName,
		LegalCopyright:   copyright,
		Numeric:          nums,
	}
}

func parseVersion(raw string) ([4]uint16, string) {
	trimmed := strings.TrimSpace(raw)
	display := strings.TrimPrefix(trimmed, "v")
	if display == "" {
		display = "0.0.0"
	}

	core := display
	if idx := strings.IndexAny(core, "-+"); idx >= 0 {
		core = core[:idx]
	}

	var nums [4]uint16
	parts := strings.Split(core, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return nums, display
	}
	for i, p := range parts {
		if p == "" {
			return [4]uint16{}, display
		}
		n, err := strconv.ParseUint(p, 10, 16)
		if err != nil {
			return [4]uint16{}, display
		}
		nums[i] = uint16(n)
	}
	return nums, display
}

func encodeVersionInfo(vi versionInfo) []byte {
	fixed := make([]byte, 52)
	le := binary.LittleEndian
	le.PutUint32(fixed[0:4], 0xFEEF04BD)                                        // dwSignature
	le.PutUint32(fixed[4:8], 0x00010000)                                        // dwStrucVersion
	le.PutUint32(fixed[8:12], uint32(vi.Numeric[0])<<16|uint32(vi.Numeric[1]))  // dwFileVersionMS
	le.PutUint32(fixed[12:16], uint32(vi.Numeric[2])<<16|uint32(vi.Numeric[3])) // dwFileVersionLS
	le.PutUint32(fixed[16:20], uint32(vi.Numeric[0])<<16|uint32(vi.Numeric[1])) // dwProductVersionMS
	le.PutUint32(fixed[20:24], uint32(vi.Numeric[2])<<16|uint32(vi.Numeric[3])) // dwProductVersionLS
	le.PutUint32(fixed[24:28], 0x0000003F)                                      // dwFileFlagsMask
	le.PutUint32(fixed[28:32], 0)                                               // dwFileFlags
	le.PutUint32(fixed[32:36], 0x00040004)                                      // VOS_NT_WINDOWS32
	le.PutUint32(fixed[36:40], 0x00000001)                                      // VFT_APP

	type kv struct{ k, v string }
	entries := []kv{
		{"FileDescription", vi.FileDescription},
		{"FileVersion", vi.FileVersion},
		{"InternalName", vi.InternalName},
		{"LegalCopyright", vi.LegalCopyright},
		{"OriginalFilename", vi.OriginalFilename},
		{"ProductName", vi.ProductName},
		{"ProductVersion", vi.ProductVersion},
	}

	var stringChildren [][]byte
	for _, e := range entries {
		if e.v == "" {
			continue
		}
		valUTF16 := encodeUTF16Z(e.v)
		stringChildren = append(stringChildren, encodeVersionBlock(e.k, 1, uint16(len(valUTF16)/2), valUTF16))
	}

	langTable := encodeVersionBlock("040904b0", 1, 0, nil, stringChildren...)
	stringFileInfo := encodeVersionBlock("StringFileInfo", 1, 0, nil, langTable)

	transVal := make([]byte, 4)
	le.PutUint16(transVal[0:2], langENUS)
	le.PutUint16(transVal[2:4], 1200) // Unicode (UTF-16)
	translation := encodeVersionBlock("Translation", 0, uint16(len(transVal)), transVal)
	varFileInfo := encodeVersionBlock("VarFileInfo", 1, 0, nil, translation)

	return encodeVersionBlock("VS_VERSION_INFO", 0, uint16(len(fixed)), fixed, stringFileInfo, varFileInfo)
}

func encodeVersionBlock(key string, wType, wValueLen uint16, value []byte, children ...[]byte) []byte {
	var buf bytes.Buffer
	buf.Write(make([]byte, 6)) // placeholder for wLength, wValueLength, wType
	buf.Write(encodeUTF16Z(key))

	if len(value) > 0 || len(children) > 0 {
		pad4(&buf)
	}
	if len(value) > 0 {
		buf.Write(value)
	}
	for i, child := range children {
		if i > 0 || len(value) > 0 {
			pad4(&buf)
		}
		buf.Write(child)
	}

	out := buf.Bytes()
	binary.LittleEndian.PutUint16(out[0:2], uint16(len(out)))
	binary.LittleEndian.PutUint16(out[2:4], wValueLen)
	binary.LittleEndian.PutUint16(out[4:6], wType)
	return out
}

func encodeUTF16Z(s string) []byte {
	u := utf16.Encode([]rune(s))
	out := make([]byte, (len(u)+1)*2)
	for i, code := range u {
		binary.LittleEndian.PutUint16(out[i*2:], code)
	}
	return out
}

func pad4(buf *bytes.Buffer) {
	if rem := buf.Len() % 4; rem != 0 {
		buf.Write(make([]byte, 4-rem))
	}
}

type resourceItem struct {
	typeID uint32
	nameID uint32
	langID uint32
	data   []byte
}

func coffArchInfo(arch string) (machine uint16, relocType uint16, err error) {
	switch arch {
	case "amd64":
		return 0x8664, 0x0003, nil // IMAGE_FILE_MACHINE_AMD64, IMAGE_REL_AMD64_ADDR32NB
	case "arm64":
		return 0xaa64, 0x0002, nil // IMAGE_FILE_MACHINE_ARM64, IMAGE_REL_ARM64_ADDR32NB
	case "386":
		return 0x014c, 0x0007, nil // IMAGE_FILE_MACHINE_I386, IMAGE_REL_I386_DIR32NB
	default:
		return 0, 0, fmt.Errorf("unsupported Windows architecture %q (want amd64, arm64 or 386)", arch)
	}
}

// buildCOFF packs Windows resources into a minimal single-section (.rsrc)
// COFF object file accepted by both Go's internal linker and external linkers
// such as MinGW ld.
func buildCOFF(arch string, items []resourceItem) ([]byte, error) {
	machine, relocType, err := coffArchInfo(arch)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, errors.New("no resources to embed")
	}

	sorted := append([]resourceItem(nil), items...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].typeID != sorted[j].typeID {
			return sorted[i].typeID < sorted[j].typeID
		}
		if sorted[i].nameID != sorted[j].nameID {
			return sorted[i].nameID < sorted[j].nameID
		}
		return sorted[i].langID < sorted[j].langID
	})

	rsrcData, relocOffsets := buildRsrcSection(sorted)

	const (
		coffHeaderSize = 20
		secHeaderSize  = 40
		relocSize      = 10
		symSize        = 18
	)

	rawOff := uint32(coffHeaderSize + secHeaderSize)
	relocOff := rawOff + uint32(len(rsrcData))
	symOff := relocOff + uint32(len(relocOffsets)*relocSize)

	var out bytes.Buffer
	le := binary.LittleEndian

	// COFF File Header (20 bytes)
	var hdr [coffHeaderSize]byte
	le.PutUint16(hdr[0:2], machine)
	le.PutUint16(hdr[2:4], 1) // NumberOfSections
	le.PutUint32(hdr[4:8], 0) // TimeDateStamp (deterministic)
	le.PutUint32(hdr[8:12], symOff)
	le.PutUint32(hdr[12:16], 1) // NumberOfSymbols
	le.PutUint16(hdr[16:18], 0) // SizeOfOptionalHeader
	le.PutUint16(hdr[18:20], 0) // Characteristics
	out.Write(hdr[:])

	// Section Header for .rsrc (40 bytes)
	var sec [secHeaderSize]byte
	copy(sec[0:8], ".rsrc")
	le.PutUint32(sec[16:20], uint32(len(rsrcData)))
	le.PutUint32(sec[20:24], rawOff)
	le.PutUint32(sec[24:28], relocOff)
	le.PutUint16(sec[32:34], uint16(len(relocOffsets)))
	// IMAGE_SCN_CNT_INITIALIZED_DATA | IMAGE_SCN_MEM_READ | IMAGE_SCN_ALIGN_4BYTES
	le.PutUint32(sec[36:40], 0x40300040)
	out.Write(sec[:])

	// .rsrc raw data
	out.Write(rsrcData)

	// Relocations: one ADDR32NB relocation per IMAGE_RESOURCE_DATA_ENTRY.OffsetToData
	for _, off := range relocOffsets {
		var rel [relocSize]byte
		le.PutUint32(rel[0:4], off)
		le.PutUint32(rel[4:8], 0) // symbol index 0 (.rsrc)
		le.PutUint16(rel[8:10], relocType)
		out.Write(rel[:])
	}

	// Symbol table: single static section symbol ".rsrc"
	var sym [symSize]byte
	copy(sym[0:8], ".rsrc")
	le.PutUint32(sym[8:12], 0)  // Value
	le.PutUint16(sym[12:14], 1) // SectionNumber (1-based)
	le.PutUint16(sym[14:16], 0) // Type
	sym[16] = 3                 // IMAGE_SYM_CLASS_STATIC
	sym[17] = 0                 // NumberOfAuxSymbols
	out.Write(sym[:])

	// Empty COFF string table (4-byte length = 4)
	var strTbl [4]byte
	le.PutUint32(strTbl[:], 4)
	out.Write(strTbl[:])

	return out.Bytes(), nil
}

func buildRsrcSection(items []resourceItem) ([]byte, []uint32) {
	type langGroup struct {
		langID uint32
		data   []byte
	}
	type nameGroup struct {
		nameID uint32
		langs  []langGroup
	}
	type typeGroup struct {
		typeID uint32
		names  []nameGroup
	}

	var tree []typeGroup
	for _, it := range items {
		if len(tree) == 0 || tree[len(tree)-1].typeID != it.typeID {
			tree = append(tree, typeGroup{typeID: it.typeID})
		}
		tg := &tree[len(tree)-1]
		if len(tg.names) == 0 || tg.names[len(tg.names)-1].nameID != it.nameID {
			tg.names = append(tg.names, nameGroup{nameID: it.nameID})
		}
		ng := &tg.names[len(tg.names)-1]
		ng.langs = append(ng.langs, langGroup{langID: it.langID, data: it.data})
	}

	// Layout offsets for the 3-level directory tables, then data entries, then raw payloads.
	const (
		dirHeaderSize = 16
		dirEntrySize  = 8
		dataEntrySize = 16
	)

	offset := uint32(dirHeaderSize + len(tree)*dirEntrySize)
	typeDirOffsets := make([]uint32, len(tree))
	for i, tg := range tree {
		typeDirOffsets[i] = offset
		offset += uint32(dirHeaderSize + len(tg.names)*dirEntrySize)
	}

	nameDirOffsets := make([][]uint32, len(tree))
	leafCount := 0
	for i, tg := range tree {
		nameDirOffsets[i] = make([]uint32, len(tg.names))
		for j, ng := range tg.names {
			nameDirOffsets[i][j] = offset
			offset += uint32(dirHeaderSize + len(ng.langs)*dirEntrySize)
			leafCount += len(ng.langs)
		}
	}

	dataEntryStart := offset
	payloadStart := dataEntryStart + uint32(leafCount*dataEntrySize)

	var (
		buf          bytes.Buffer
		relocOffsets []uint32
		payloads     bytes.Buffer
	)
	le := binary.LittleEndian

	writeDirHeader := func(numIDEntries int) {
		var h [dirHeaderSize]byte
		le.PutUint16(h[14:16], uint16(numIDEntries))
		buf.Write(h[:])
	}
	writeDirEntry := func(id, childOff uint32, isDir bool) {
		var e [dirEntrySize]byte
		le.PutUint32(e[0:4], id)
		if isDir {
			childOff |= 0x80000000
		}
		le.PutUint32(e[4:8], childOff)
		buf.Write(e[:])
	}

	// Level 1: resource types
	writeDirHeader(len(tree))
	for i, tg := range tree {
		writeDirEntry(tg.typeID, typeDirOffsets[i], true)
	}

	// Level 2: resource names/IDs
	for i, tg := range tree {
		writeDirHeader(len(tg.names))
		for j, ng := range tg.names {
			writeDirEntry(ng.nameID, nameDirOffsets[i][j], true)
		}
	}

	// Level 3: languages -> data entries
	leafIdx := 0
	for _, tg := range tree {
		for _, ng := range tg.names {
			writeDirHeader(len(ng.langs))
			for _, lg := range ng.langs {
				entryOff := dataEntryStart + uint32(leafIdx*dataEntrySize)
				writeDirEntry(lg.langID, entryOff, false)
				leafIdx++
			}
		}
	}

	// Data entries + accumulated payloads
	for _, tg := range tree {
		for _, ng := range tg.names {
			for _, lg := range ng.langs {
				pad4(&payloads)
				dataOff := payloadStart + uint32(payloads.Len())
				relocOffsets = append(relocOffsets, uint32(buf.Len()))

				var de [dataEntrySize]byte
				le.PutUint32(de[0:4], dataOff)
				le.PutUint32(de[4:8], uint32(len(lg.data)))
				buf.Write(de[:])

				payloads.Write(lg.data)
			}
		}
	}

	pad4(&payloads)
	buf.Write(payloads.Bytes())
	return buf.Bytes(), relocOffsets
}
