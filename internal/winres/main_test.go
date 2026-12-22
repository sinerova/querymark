package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		in      string
		nums    [4]uint16
		display string
	}{
		{"v1.2.3", [4]uint16{1, 2, 3, 0}, "1.2.3"},
		{"1.2.3.4", [4]uint16{1, 2, 3, 4}, "1.2.3.4"},
		{"v2.1.0-rc.1+abc", [4]uint16{2, 1, 0, 0}, "2.1.0-rc.1+abc"},
		{"1.0", [4]uint16{1, 0, 0, 0}, "1.0"},
		{"dev", [4]uint16{0, 0, 0, 0}, "dev"},
		{"", [4]uint16{0, 0, 0, 0}, "0.0.0"},
		{"v99999.0.0", [4]uint16{0, 0, 0, 0}, "99999.0.0"},
	}
	for _, tc := range tests {
		nums, display := parseVersion(tc.in)
		if nums != tc.nums || display != tc.display {
			t.Errorf("parseVersion(%q) = (%v, %q), want (%v, %q)", tc.in, nums, display, tc.nums, tc.display)
		}
	}
}

func TestResizeAreaPreservesTransparencyAndColor(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 64, 64))
	// Left half opaque mint, right half fully transparent (with non-zero RGB
	// garbage underneath to verify premultiplied averaging ignores transparent RGB).
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			if x < 32 {
				src.SetNRGBA(x, y, color.NRGBA{R: 60, G: 210, B: 180, A: 255})
			} else {
				src.SetNRGBA(x, y, color.NRGBA{R: 255, G: 0, B: 0, A: 0})
			}
		}
	}

	lin := toLinearPremul(src)
	dst := resizeArea(lin, 16, 16)
	if dst.Bounds() != image.Rect(0, 0, 16, 16) {
		t.Fatalf("unexpected bounds: %v", dst.Bounds())
	}

	// Solid interior pixel stays exact.
	left := dst.NRGBAAt(2, 8)
	if left != (color.NRGBA{R: 60, G: 210, B: 180, A: 255}) {
		t.Errorf("solid pixel = %+v, want {60 210 180 255}", left)
	}
	// Transparent interior pixel stays zeroed.
	right := dst.NRGBAAt(13, 8)
	if right.A != 0 {
		t.Errorf("transparent pixel alpha = %d, want 0", right.A)
	}

	// Straddling seam at odd target width (15px): seam pixel must preserve mint RGB, not bleed red.
	odd := resizeArea(lin, 15, 15)
	seam := odd.NRGBAAt(7, 7)
	if seam.A == 0 || seam.A == 255 {
		t.Errorf("expected semi-transparent seam pixel, got alpha=%d", seam.A)
	}
	if seam.R > 70 || seam.G < 200 || seam.B < 170 {
		t.Errorf("seam pixel RGB bled transparent color: %+v", seam)
	}
}

// TestGenerate checks the resources built for each architecture, and that
// building them again gives the same file.
func TestGenerate(t *testing.T) {
	// The app's icon is large, and slow to resize, so one architecture has
	// it and the others a small one.
	appIcon := filepath.Join("..", "..", "cmd", "querymark", "Icon.png")
	small := filepath.Join(t.TempDir(), "small.png")
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for i := range img.Pix {
		img.Pix[i] = uint8(i)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(small, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	vi := buildVersionInfo("v1.2.3", "Querymark", "Querymark DNS Benchmark", "querymark.exe", "querymark", "Licensed under GNU AGPL-3.0")
	build := func(t *testing.T, icon, arch string) []byte {
		t.Helper()
		out := filepath.Join(t.TempDir(), "rsrc.syso")
		if err := generate(icon, out, arch, vi); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}

	for _, tc := range []struct {
		icon      string
		arch      string
		machine   uint16
		relocType uint16
	}{
		{appIcon, "amd64", 0x8664, 0x0003},
		{small, "arm64", 0xaa64, 0x0002},
		{small, "386", 0x014c, 0x0007},
	} {
		t.Run(tc.arch, func(t *testing.T) {
			verifyCOFFStructure(t, build(t, tc.icon, tc.arch), tc.machine, tc.relocType)
		})
	}
	if !bytes.Equal(build(t, small, "amd64"), build(t, small, "amd64")) {
		t.Error("the same icon and version give different files")
	}
}

func verifyCOFFStructure(t *testing.T, raw []byte, wantMachine, wantReloc uint16) {
	t.Helper()
	le := binary.LittleEndian

	if len(raw) < 60 {
		t.Fatalf("COFF too small: %d bytes", len(raw))
	}
	if got := le.Uint16(raw[0:2]); got != wantMachine {
		t.Errorf("machine = 0x%x, want 0x%x", got, wantMachine)
	}
	if got := le.Uint16(raw[2:4]); got != 1 {
		t.Errorf("sections = %d, want 1", got)
	}
	symOff := le.Uint32(raw[8:12])
	symCount := le.Uint32(raw[12:16])
	if symCount != 1 {
		t.Errorf("symbols = %d, want 1", symCount)
	}

	secName := string(bytes.TrimRight(raw[20:28], "\x00"))
	if secName != ".rsrc" {
		t.Errorf("section name = %q, want .rsrc", secName)
	}
	rawSize := le.Uint32(raw[36:40])
	rawOff := le.Uint32(raw[40:44])
	relocOff := le.Uint32(raw[44:48])
	relocCount := le.Uint16(raw[52:54])

	wantLeaves := uint16(len(iconSizes) + 2) // N icons + 1 group icon + 1 version info
	if relocCount != wantLeaves {
		t.Errorf("relocations = %d, want %d", relocCount, wantLeaves)
	}
	if rawOff != 60 {
		t.Errorf("rawOff = %d, want 60", rawOff)
	}
	if relocOff != rawOff+rawSize {
		t.Errorf("relocOff = %d, want %d", relocOff, rawOff+rawSize)
	}
	if symOff != relocOff+uint32(relocCount)*10 {
		t.Errorf("symOff = %d, want %d", symOff, relocOff+uint32(relocCount)*10)
	}

	rsrc := raw[rawOff : rawOff+rawSize]

	// Check every relocation points inside .rsrc and uses the expected type.
	for i := 0; i < int(relocCount); i++ {
		off := relocOff + uint32(i*10)
		va := le.Uint32(raw[off : off+4])
		symIdx := le.Uint32(raw[off+4 : off+8])
		rtype := le.Uint16(raw[off+8 : off+10])
		if symIdx != 0 {
			t.Errorf("reloc %d symIdx = %d, want 0", i, symIdx)
		}
		if rtype != wantReloc {
			t.Errorf("reloc %d type = 0x%x, want 0x%x", i, rtype, wantReloc)
		}
		if va+16 > rawSize {
			t.Errorf("reloc %d VA 0x%x out of bounds (rawSize=0x%x)", i, va, rawSize)
		}
	}

	// Walk the 3-level resource directory and validate payloads.
	numTypes := int(le.Uint16(rsrc[14:16]))
	if numTypes != 3 {
		t.Fatalf("resource type count = %d, want 3", numTypes)
	}

	var gotIcons, gotGroupIcons, gotVersions int
	for i := 0; i < numTypes; i++ {
		eOff := 16 + i*8
		typeID := le.Uint32(rsrc[eOff : eOff+4])
		dirOff := le.Uint32(rsrc[eOff+4:eOff+8]) &^ 0x80000000
		numNames := int(le.Uint16(rsrc[dirOff+14 : dirOff+16]))

		for j := 0; j < numNames; j++ {
			neOff := dirOff + 16 + uint32(j*8)
			langDirOff := le.Uint32(rsrc[neOff+4:neOff+8]) &^ 0x80000000
			numLangs := int(le.Uint16(rsrc[langDirOff+14 : langDirOff+16]))
			if numLangs != 1 {
				t.Fatalf("type %d entry %d lang count = %d, want 1", typeID, j, numLangs)
			}
			leOff := langDirOff + 16
			dataEntryOff := le.Uint32(rsrc[leOff+4 : leOff+8])
			dataOff := le.Uint32(rsrc[dataEntryOff : dataEntryOff+4])
			dataSize := le.Uint32(rsrc[dataEntryOff+4 : dataEntryOff+8])
			payload := rsrc[dataOff : dataOff+dataSize]

			switch typeID {
			case rtIcon:
				gotIcons++
				size := iconSizes[j]
				if size == 256 {
					img, err := png.Decode(bytes.NewReader(payload))
					if err != nil {
						t.Fatalf("256px RT_ICON is not valid PNG: %v", err)
					}
					if img.Bounds().Dx() != 256 || img.Bounds().Dy() != 256 {
						t.Errorf("256px RT_ICON decoded to %v", img.Bounds())
					}
				} else {
					if le.Uint32(payload[0:4]) != 40 {
						t.Errorf("%dpx DIB biSize = %d, want 40", size, le.Uint32(payload[0:4]))
					}
					if int(le.Uint32(payload[4:8])) != size || int(le.Uint32(payload[8:12])) != size*2 {
						t.Errorf("%dpx DIB dims = %dx%d, want %dx%d", size, le.Uint32(payload[4:8]), le.Uint32(payload[8:12]), size, size*2)
					}
				}
			case rtGroupIcon:
				gotGroupIcons++
				if got := int(le.Uint16(payload[4:6])); got != len(iconSizes) {
					t.Errorf("GRPICONDIR count = %d, want %d", got, len(iconSizes))
				}
			case rtVersion:
				gotVersions++
				// Verify VS_FIXEDFILEINFO signature is present and declared wLength matches payload size.
				if int(le.Uint16(payload[0:2])) != len(payload) {
					t.Errorf("VS_VERSION_INFO wLength = %d, want %d", le.Uint16(payload[0:2]), len(payload))
				}
				if !bytes.Contains(payload, []byte{0xbd, 0x04, 0xef, 0xfe}) {
					t.Error("VS_FIXEDFILEINFO signature missing")
				}
				if !bytes.Contains(payload, encodeUTF16Z("Querymark")) {
					t.Error("ProductName 'Querymark' missing from VS_VERSION_INFO")
				}
			}
		}
	}

	if gotIcons != len(iconSizes) || gotGroupIcons != 1 || gotVersions != 1 {
		t.Errorf("resources = (icons=%d, group=%d, version=%d), want (%d, 1, 1)", gotIcons, gotGroupIcons, gotVersions, len(iconSizes))
	}
}
