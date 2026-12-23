//go:build driver

// This file is part of the app only when the driver builds it, which adds
// it to cmd/querymark with go build's -overlay. It answers what cannot be
// seen from outside the app: what the window looks like, and what it says.
package main

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"log"
	"net"
	"net/http"
	"os"

	"golang.org/x/image/draw"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/test"
)

func init() {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	reply := func(path string, f func(http.ResponseWriter, *http.Request, fyne.Canvas)) {
		http.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			fyne.DoAndWait(func() {
				if ws := fyne.CurrentApp().Driver().AllWindows(); len(ws) > 0 {
					f(w, r, ws[0].Canvas())
				} else {
					http.Error(w, "the app has no window", http.StatusServiceUnavailable)
				}
			})
		})
	}
	reply("/scale", func(w http.ResponseWriter, _ *http.Request, c fyne.Canvas) {
		json.NewEncoder(w).Encode(c.Scale())
	})
	reply("/texts", func(w http.ResponseWriter, _ *http.Request, c fyne.Canvas) {
		json.NewEncoder(w).Encode(texts(c))
	})
	reply("/shot", func(w http.ResponseWriter, r *http.Request, c fyne.Canvas) {
		img := c.Capture()
		if !r.URL.Query().Has("full") {
			// One pixel for each unit of position.
			size := c.Size()
			small := image.NewRGBA(image.Rect(0, 0, int(size.Width), int(size.Height)))
			draw.BiLinear.Scale(small, small.Bounds(), img, img.Bounds(), draw.Src, nil)
			img = small
		}
		png.Encode(w, img)
	})
	go func() { log.Fatal(http.Serve(l, nil)) }()
	// The driver reads this from the log.
	fmt.Fprintln(os.Stderr, "[driver]", os.Getpid(), l.Addr())
}

// text is a text in the window and where its middle is. Layer 0 is the
// window itself, and those above it are the dialogs and menus open over it.
type text struct {
	Layer int
	X, Y  float32
	Text  string
}

func texts(c fyne.Canvas) []text {
	all := []text{}
	for layer, root := range append([]fyne.CanvasObject{c.Content()}, c.Overlays().List()...) {
		walk(root, fyne.Position{}, fyne.Position{}, fyne.NewPos(c.Size().Width, c.Size().Height), func(t *canvas.Text, x, y float32) {
			all = append(all, text{layer, x, y, t.Text})
		})
	}
	return all
}

// walk calls f for each text drawn under o, which is at pos in its parent,
// at parent, and seen between the corners from and to. Texts that are
// hidden, or scrolled out of sight, are left out.
func walk(o fyne.CanvasObject, parent, from, to fyne.Position, f func(t *canvas.Text, x, y float32)) {
	if o == nil || !o.Visible() {
		return
	}
	pos, size := parent.Add(o.Position()), o.Size()
	var children []fyne.CanvasObject
	switch o := o.(type) {
	case *canvas.Text:
		drawn := o.MinSize()
		x, y := pos.X+drawn.Width/2, pos.Y+size.Height/2
		switch o.Alignment {
		case fyne.TextAlignCenter:
			x = pos.X + size.Width/2
		case fyne.TextAlignTrailing:
			x = pos.X + size.Width - drawn.Width/2
		}
		if o.Text != "" && x >= from.X && x <= to.X && y >= from.Y && y <= to.Y {
			f(o, x, y)
		}
	case *fyne.Container:
		children = o.Objects
	case fyne.Widget:
		children = test.WidgetRenderer(o).Objects()
	}
	switch o.(type) {
	case *container.Scroll, *container.Clip:
		from = fyne.NewPos(max(from.X, pos.X), max(from.Y, pos.Y))
		to = fyne.NewPos(min(to.X, pos.X+size.Width), min(to.Y, pos.Y+size.Height))
	}
	for _, child := range children {
		walk(child, pos, from, to, f)
	}
}
