//go:build linux

package gtkui

// The overlay: a strip at the bottom of the screen that shows what dict4win
// hears while it types, with the words that may still change. It floats
// over the other windows and never takes the focus, so that the typing goes
// where the user was; clicks go through it. Only on X11.

import (
	"github.com/jwijenbergh/puregotk/v4/gdk"
	"github.com/jwijenbergh/puregotk/v4/gtk"
	"github.com/jwijenbergh/puregotk/v4/pango"
)

const overlayWidth = 640

type overlay struct {
	win  *gtk.Window
	text *gtk.Label
	x    x11Window
	ok   bool // it floats; false until the first show, or when it cannot
	made bool
}

func newOverlay() *overlay {
	o := &overlay{win: gtk.NewWindow()}
	o.win.SetDecorated(false)
	o.win.SetResizable(false)
	o.win.SetTitle(appName)
	o.win.AddCssClass("overlay")
	box := gtk.NewBox(gtk.OrientationHorizontalValue, 10)
	box.AddCssClass("overlay")
	box.SetSizeRequest(overlayWidth, -1)
	dot := gtk.NewLabel("●")
	dot.AddCssClass("dot")
	o.text = gtk.NewLabel("")
	o.text.SetXalign(0)
	o.text.SetHexpand(true)
	o.text.SetEllipsize(pango.EllipsizeStartValue) // the newest words show
	box.Append(&dot.Widget)
	box.Append(&o.text.Widget)
	o.win.SetChild(&box.Widget)
	// The window has to float before it is mapped: right after GTK made
	// its X11 window.
	onOverlayRealize = func(gtk.Widget) {
		if x, ok := x11Of(gdk.DisplayGetDefault().GoPointer(), o.win.GetSurface().GoPointer()); ok {
			x.float()
			o.x, o.ok = x, true
		}
	}
	o.win.ConnectRealize(&onOverlayRealize)
	return o
}

var onOverlayRealize func(gtk.Widget)

// show shows text in the overlay; dim is for what dict4win says itself
// ("Starting...") rather than what it heard. Empty text says that it
// listens.
func (o *overlay) show(text string, dim bool) {
	if o.made && !o.ok {
		return // not on X11
	}
	if text == "" {
		text, dim = "Listening...", true
	}
	o.text.SetText(text)
	if dim {
		o.text.AddCssClass("dim")
	} else {
		o.text.RemoveCssClass("dim")
	}
	wasVisible := o.win.GetVisible()
	o.win.SetVisible(true)
	if !o.made {
		o.made = true
		if !o.ok {
			o.win.SetVisible(false)
			return
		}
	}
	if !wasVisible {
		o.place()
	}
}

// place puts the overlay at the bottom of its monitor, above the others.
func (o *overlay) place() {
	d := gdk.DisplayGetDefault()
	m := d.GetMonitorAtSurface(o.win.GetSurface())
	if m == nil {
		return
	}
	var r gdk.Rectangle
	m.GetGeometry(&r)
	s := m.GetScaleFactor()
	if s < 1 {
		s = 1
	}
	left := r.X + (r.Width-overlayWidth)/2
	top := r.Y + r.Height - 140
	o.x.moveToTop(left*s, top*s)
}

func (o *overlay) hide() {
	if o.made {
		o.win.SetVisible(false)
	}
}

func (o *overlay) destroy() { o.win.Destroy() }

func (a *App) showOverlay(text string, dim bool) {
	if a.overlay != nil {
		a.overlay.show(text, dim)
	}
}

func (a *App) hideOverlay() {
	if a.overlay != nil {
		a.overlay.hide()
	}
}
