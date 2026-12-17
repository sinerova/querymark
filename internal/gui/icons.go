package gui

import (
	"fmt"
	"image/color"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
)

// icon is a monochrome line icon on a 24×24 grid, stroked 1.75 units wide
// with round caps and joins: about 1px at the 14px the controls draw it.
//
// Fyne's themed resources recolor only an SVG's fills, which would fill
// these outlines solid and leave their strokes black, so icons are tinted
// here instead: one resource per icon and color, named for both, so a new
// theme or state draws a fresh, correctly colored raster.
type icon struct {
	name string
	body string // SVG elements, stroked in the tint
}

// The icon set.
var (
	iconPlay      = &icon{"play", `<path d="M8 5.2 L18.8 12 L8 18.8 Z"/>`}
	iconStop      = &icon{"stop", `<rect x="6" y="6" width="12" height="12" rx="2"/>`}
	iconExport    = &icon{"export", `<path d="M12 14.5 L12 4"/><path d="M7.5 8.5 L12 4 L16.5 8.5"/><path d="M5 13.5 L5 19.5 L19 19.5 L19 13.5"/>`}
	iconSettings  = &icon{"settings", `<path d="M4 8 L12.5 8"/><path d="M17.5 8 L20 8"/><circle cx="15" cy="8" r="2.5"/><path d="M4 16 L6.5 16"/><path d="M11.5 16 L20 16"/><circle cx="9" cy="16" r="2.5"/>`}
	iconSearch    = &icon{"search", `<circle cx="10.5" cy="10.5" r="6"/><path d="M15 15 L19.5 19.5"/>`}
	iconInspector = &icon{"inspector", `<rect x="3.5" y="4.5" width="17" height="15" rx="2"/><path d="M14.5 4.5 L14.5 19.5"/>`}
	iconCopy      = &icon{"copy", `<rect x="8.5" y="8.5" width="11.5" height="11.5" rx="2"/><path d="M15.5 8.5 L15.5 6 Q15.5 4 13.5 4 L6 4 Q4 4 4 6 L4 13.5 Q4 15.5 6 15.5 L8.5 15.5"/>`}
	iconCheck     = &icon{"check", `<path d="M5 12.5 L10 17.5 L19.5 7"/>`}
	iconAdd       = &icon{"add", `<path d="M12 5 L12 19"/><path d="M5 12 L19 12"/>`}
	iconDelete    = &icon{"delete", `<path d="M4.5 7 L19.5 7"/><path d="M9.5 7 L9.5 4.5 L14.5 4.5 L14.5 7"/><path d="M6.5 7 L7.5 19.5 L16.5 19.5 L17.5 7"/><path d="M10.25 11 L10.25 16"/><path d="M13.75 11 L13.75 16"/>`}
	iconFolder    = &icon{"folder", `<path d="M3.5 7 L3.5 18 Q3.5 19.5 5 19.5 L19 19.5 Q20.5 19.5 20.5 18 L20.5 9.5 Q20.5 8 19 8 L12 8 L10 5.5 L5 5.5 Q3.5 5.5 3.5 7 Z"/>`}
	iconClose     = &icon{"close", `<path d="M7 7 L17 17"/><path d="M17 7 L7 17"/>`}
)

// iconCache holds the tinted icons drawn so far. It stays small: a dozen
// icons in the few inks of two palettes.
var iconCache = struct {
	sync.Mutex
	m map[iconKey]fyne.Resource
}{m: make(map[iconKey]fyne.Resource)}

type iconKey struct {
	name string
	ink  color.NRGBA
}

// tinted is the icon drawn in c, as an SVG resource.
func (ic *icon) tinted(c color.Color) fyne.Resource {
	ink := color.NRGBAModel.Convert(c).(color.NRGBA)
	key := iconKey{ic.name, ink}
	iconCache.Lock()
	defer iconCache.Unlock()
	if r, ok := iconCache.m[key]; ok {
		return r
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24">`+
		`<g fill="none" stroke="#%02x%02x%02x" stroke-opacity="%.3f" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">%s</g></svg>`,
		ink.R, ink.G, ink.B, float64(ink.A)/0xff, ic.body)
	name := fmt.Sprintf("qm-%s-%02x%02x%02x%02x.svg", ic.name, ink.R, ink.G, ink.B, ink.A)
	r := fyne.NewStaticResource(name, []byte(svg))
	iconCache.m[key] = r
	return r
}

// iconSize is the size controls draw their icons at.
const iconSize = 14

// newIconImage is an empty image for a tinted icon, scaled to fit.
func newIconImage() *canvas.Image {
	img := canvas.NewImageFromResource(nil)
	img.FillMode = canvas.ImageFillContain
	return img
}

// setIcon shows ic in c on img, or hides img when ic is nil. It reports
// whether the image changed and must be refreshed.
func setIcon(img *canvas.Image, ic *icon, c color.Color) bool {
	if ic == nil {
		changed := !img.Hidden
		img.Hidden, img.Resource = true, nil
		return changed
	}
	r := ic.tinted(c)
	changed := img.Hidden || img.Resource != r
	img.Hidden, img.Resource = false, r
	return changed
}
