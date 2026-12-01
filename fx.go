package main

// The motion of the whole interface, in one place. Screens don't animate themselves: App.draw
// draws a screen as always, and uiFX then looks at what changed since the last frame and moves
// the finished picture. So every screen, also one added later, gets:
//
//   - a screen opening slides in with a little bounce, going back slides the other way
//   - a box (anything drawn with dsAlert) pops in and shrinks away
//   - a "bump" (the end of a list or slider) stretches the screen like a rubber band
//
// Three small things are asked for by the code that draws them: slide (a page changed inside one
// screen), selOffset (the highlight in lists) and the spring of the home strip.
//
// Nothing waits for an animation: keys act at once, and a change during one starts from what is
// on the screen then. They take less than 0.2 s (the home strip a bit more after a big jump;
// opening an app has its own, longer animation, in home.go). Settings > Screen > Animations turns them
// off. Scripted runs and tests don't animate unless they ask to.

import (
	"math"
	"time"
)

const (
	fxSlideTime  = 170 * time.Millisecond
	fxPopTime    = 150 * time.Millisecond
	fxShrinkTime = 100 * time.Millisecond
	fxBandTime   = 190 * time.Millisecond
	fxSelTime    = 130 * time.Millisecond
	fxKeyTime    = 150 * time.Millisecond

	fxSlideX = 64 // px a screen comes in from the side
	fxSlideY = 36 // or from above or below
	fxBandPx = 11 // px the rubber band would stretch (its spring only reaches about 80%)
	fxSelMax = 5  // px the highlight lags behind: more would leave the chosen text unreadable

	fxFrame = 16 * time.Millisecond // between frames while something moves: the LCD shows 69 a second at most
)

type fxKind int

const (
	fxNone fxKind = iota
	fxSlide
	fxPop
	fxShrink
)

type fxRect struct{ x, y, w, h int }

// inside is r kept on the screen.
func (r fxRect) inside() fxRect {
	x0, y0 := max(0, r.x), max(0, r.y)
	x1, y1 := min(W, r.x+r.w), min(H, r.y+r.h)
	if x1 <= x0 || y1 <= y0 {
		return fxRect{}
	}
	return fxRect{x0, y0, x1 - x0, y1 - y0}
}

type uiFX struct {
	on  bool
	now func() time.Time // (tests have their own clock)

	// what the last frame showed
	seen  bool
	view  View
	under View // the screen below view
	depth int
	box   fxRect // the box on it, if any

	// the transition
	kind    fxKind
	start   time.Time
	dx, dy  int // which way a slide goes: the side it comes from
	old     []uint16
	oldBox  fxRect
	bottom  int // the rows a slide moves end here
	wantX   int // a slide asked for with slide
	wantY   int
	want    bool
	last    []uint16 // the frame before this one
	scratch []uint16

	bandAt   time.Time
	bandX    int // the end that was reached: -1 left or top, 1 right or bottom
	bandY    int
	selOwner View
	selSel   int
	selTop   int
	selAt    time.Time
	selFrom  int
	locked   bool // the last frame was locked
}

func (f *uiFX) clock() time.Time {
	if f.now != nil {
		return f.now()
	}
	return time.Now()
}

// forget drops what's going on, and what was on the screen: the next frame just appears.
func (f *uiFX) forget() {
	f.seen, f.kind, f.want = false, fxNone, false
	f.bandAt, f.selAt, f.selOwner = time.Time{}, time.Time{}, nil
}

// progress is how far something that started at t and takes d is: 0..1, 1 when it's over.
func (f *uiFX) progress(t time.Time, d time.Duration) float64 {
	if t.IsZero() {
		return 1
	}
	e := f.clock().Sub(t)
	if e < 0 || e >= d { // (the clock can be set while one runs)
		return 1
	}
	return float64(e) / float64(d)
}

// active: something is moving, so frames are wanted as fast as the screen takes them.
func (f *uiFX) active() bool {
	return f.on && (f.kind != fxNone || f.progress(f.bandAt, fxBandTime) < 1 || f.progress(f.selAt, fxSelTime) < 1)
}

// springOut goes from 0 to 1, a bit over, and back: the bounce. more is how far over.
func springOut(p, more float64) float64 {
	q := p - 1
	return 1 + (more+1)*q*q*q + more*q*q
}

// bandPull is how far the rubber band is stretched p of the way through: quickly out, back, and
// a touch past where it was.
func bandPull(p float64) float64 {
	t := p * fxBandTime.Seconds()
	return 1.9 * math.Exp(-18*t) * math.Sin(28*t)
}

// slide has the next frame slide in from the right (dx 1), left (-1), below (dy 1) or above (-1):
// for a page that changes inside one screen.
func (a *App) slide(dx, dy int) {
	if a.fx.on {
		a.fx.want, a.fx.wantX, a.fx.wantY = true, dx, dy
		a.fx.selOwner = nil // another list: its highlight starts where it is
	}
}

// band stretches the screen: a key went past the end. name is the key.
func (f *uiFX) band(name string) {
	dir, ok := map[string][2]int{"UP": {0, -1}, "DOWN": {0, 1}, "LEFT": {-1, 0}, "RIGHT": {1, 0}}[name]
	if !f.on || !ok || f.progress(f.bandAt, fxBandTime) < 0.6 { // (a held key doesn't start it over and over)
		return
	}
	f.bandAt, f.bandX, f.bandY = f.clock(), dir[0], dir[1]
}

// selOffset is how many px from its place a list draws its highlight: it springs from the row it
// left to the one it's on. owner is the screen with the list, top its first visible row. Only
// the screen in front moves: a menu draws the list below it too, and they would undo each other.
func (a *App) selOffset(owner View, sel, top, rowH int) int {
	f := &a.fx
	if !f.on || owner != a.top() {
		return 0
	}
	if f.selOwner != owner {
		f.selOwner, f.selSel, f.selTop, f.selAt = owner, sel, top, time.Time{}
		return 0
	}
	if sel != f.selSel || top != f.selTop {
		moved := (f.selSel-f.selTop)*rowH - (sel-top)*rowH // on the screen; 0 when the list scrolled instead
		if moved == 0 {
			moved = (f.selSel - sel) * rowH
		}
		f.selFrom = max(-fxSelMax, min(fxSelMax, moved))
		f.selSel, f.selTop, f.selAt = sel, top, f.clock()
	}
	p := f.progress(f.selAt, fxSelTime)
	if p >= 1 {
		return 0
	}
	return int(math.Round(float64(f.selFrom) * (1 - springOut(p, 3.2))))
}

// before keeps what's on the screen, before the next frame is drawn over it.
func (f *uiFX) before(px []uint16) {
	if !f.on {
		return
	}
	if f.last == nil {
		f.last, f.old, f.scratch = make([]uint16, W*H), make([]uint16, W*H), make([]uint16, W*H)
	}
	copy(f.last, px)
}

// after looks at what changed and moves the new frame in px. box is the box on it; hasBar says
// whether it has a key bar (which stays put).
func (f *uiFX) after(a *App, px []uint16, box fxRect, hasBar bool) {
	if !f.on || f.last == nil {
		f.seen, f.want, f.kind = false, false, fxNone
		return
	}
	box = box.inside()
	view, depth := a.top(), len(a.stack)
	var under View
	if depth > 1 {
		under = a.stack[depth-2]
	}
	locked := a.lockIndex() >= 0
	if locked && !f.locked {
		// Locking shows at once, whatever is on top of it: nothing that was open may be seen any
		// more, not even fading away under an alert.
		f.kind, f.bandAt, f.selAt = fxNone, time.Time{}, time.Time{}
		clear(f.old)
		clear(f.last)
	} else if f.seen {
		f.decide(view, depth, box, hasBar)
	}
	f.locked = locked
	f.seen, f.view, f.under, f.depth, f.box, f.want = true, view, under, depth, box, false
	f.transition(px, box)
	f.stretch(px, hasBar)
}

// decide starts the transition that fits what changed, if anything did.
func (f *uiFX) decide(view View, depth int, box fxRect, hasBar bool) {
	changed := view != f.view || depth != f.depth
	go_ := func(k fxKind) {
		f.kind, f.start = k, f.clock()
		f.old, f.last = f.last, f.old
		f.oldBox = f.box
		f.bottom = H
		if hasBar {
			f.bottom = 132
		}
	}
	had, has := f.box != fxRect{}, box != fxRect{}
	switch {
	case has && (!had || changed && depth >= f.depth):
		go_(fxPop)
	case had && !has && (!changed || view == f.under):
		go_(fxShrink)
	case f.want:
		f.dx, f.dy = f.wantX, f.wantY
		go_(fxSlide)
	case changed && !has:
		f.dx, f.dy = 1, 0
		if depth < f.depth {
			f.dx = -1
		}
		go_(fxSlide)
	}
}

// fxBlend mixes two pixels: t 0 is a, 32 is b. All three colours at once, spread out in 32 bits.
func fxBlend(a, b uint16, t uint32) uint16 {
	const m = 0x07E0F81F
	x, y := (uint32(a)|uint32(a)<<16)&m, (uint32(b)|uint32(b)<<16)&m
	r := ((x*(32-t) + y*t) >> 5) & m
	return uint16(r | r>>16)
}

func fxAlpha(p, speed float64) uint32 { return uint32(max(0, min(32, p*speed*32))) }

// transition draws the frame p of the way from old to px, into px.
func (f *uiFX) transition(px []uint16, box fxRect) {
	if f.kind == fxNone {
		return
	}
	d := fxSlideTime
	switch f.kind {
	case fxPop:
		d = fxPopTime
	case fxShrink:
		d = fxShrinkTime
	}
	p := f.progress(f.start, d)
	if p >= 1 {
		f.kind = fxNone
		return
	}
	cur := f.scratch
	copy(cur, px)
	switch f.kind {
	case fxSlide:
		f.drawSlide(px, cur, p)
	case fxPop:
		t := fxAlpha(p, 2)
		for i := range px {
			px[i] = fxBlend(f.old[i], cur[i], t)
		}
		// below the box as it grows: the screen before, as dark as boxes make it
		dark := t * 12 / 32
		for y := box.y; y < box.y+box.h; y++ {
			for x := box.x; x < box.x+box.w; x++ {
				px[y*W+x] = fxBlend(f.old[y*W+x], 0, dark)
			}
		}
		fxScale(px, cur, box, 0.72+0.28*springOut(p, 2.6), fxAlpha(p, 3.2))
	case fxShrink:
		t := fxAlpha(p, 1.5)
		for i := range px {
			px[i] = fxBlend(f.old[i], cur[i], t)
		}
		b := f.oldBox
		for y := b.y; y < b.y+b.h; y++ {
			copy(px[y*W+b.x:y*W+b.x+b.w], cur[y*W+b.x:y*W+b.x+b.w])
		}
		fxScale(px, f.old, b, 1-0.22*p*p, 32-t)
	}
}

// drawSlide moves cur in over old, which moves a little the other way and fades. Where the
// bounce goes past the edge, the edge is drawn on: mostly paper, so it looks stretched.
func (f *uiFX) drawSlide(px, cur []uint16, p float64) {
	left := 1 - springOut(p, 2)
	ox, oy := int(math.Round(float64(f.dx*fxSlideX)*left)), int(math.Round(float64(f.dy*fxSlideY)*left))
	bx, by := -int(float64(f.dx)*18*p), -int(float64(f.dy)*12*p)
	t := fxAlpha(p, 2.6)
	for y := barH; y < f.bottom; y++ {
		row := px[y*W : y*W+W]
		ny := max(barH, min(f.bottom-1, y-oy)) * W
		newRow := cur[ny : ny+W]
		py := max(barH, min(f.bottom-1, y-by)) * W
		oldRow := f.old[py : py+W]
		if t >= 32 {
			for x := range row {
				row[x] = newRow[max(0, min(W-1, x-ox))]
			}
			continue
		}
		for x := range row {
			row[x] = fxBlend(oldRow[max(0, min(W-1, x-bx))], newRow[max(0, min(W-1, x-ox))], t)
		}
	}
}

// fxScale draws the box b of src scaled by s around its middle, into dst, t (0..32) solid.
func fxScale(dst, src []uint16, b fxRect, s float64, t uint32) {
	w, h := int(float64(b.w)*s+0.5), int(float64(b.h)*s+0.5)
	if w < 1 || h < 1 || t == 0 {
		return
	}
	x0, y0 := b.x+(b.w-w)/2, b.y+(b.h-h)/2
	for y := max(0, y0); y < min(H, y0+h); y++ {
		sy := (b.y + (y-y0)*b.h/h) * W
		for x := max(0, x0); x < min(W, x0+w); x++ {
			c := src[sy+b.x+(x-x0)*b.w/w]
			if t < 32 {
				c = fxBlend(dst[y*W+x], c, t)
			}
			dst[y*W+x] = c
		}
	}
}

// stretch is the rubber band: the screen between the title and the key bar, held at the end that
// was reached and pulled out from there. Nothing is left empty.
func (f *uiFX) stretch(px []uint16, hasBar bool) {
	p := f.progress(f.bandAt, fxBandTime)
	if p >= 1 {
		return
	}
	pull := bandPull(p) * fxBandPx
	y0, y1 := barH, H
	if hasBar {
		y1 = 132
	}
	cur := f.scratch
	copy(cur, px)
	from := func(v, lo, hi, dir int) int { // where v of lo..hi comes from
		n := float64(hi - lo)
		k := n / (n + pull)
		if dir < 0 {
			return max(lo, min(hi-1, lo+int(float64(v-lo)*k)))
		}
		return max(lo, min(hi-1, hi-1-int(float64(hi-1-v)*k)))
	}
	if f.bandY != 0 {
		for y := y0; y < y1; y++ {
			s := from(y, y0, y1, f.bandY) * W
			copy(px[y*W:y*W+W], cur[s:s+W])
		}
		return
	}
	var col [W]int
	for x := range col {
		col[x] = from(x, 0, W, f.bandX)
	}
	for y := y0; y < y1; y++ {
		row, src := px[y*W:y*W+W], cur[y*W:y*W+W]
		for x := range row {
			row[x] = src[col[x]]
		}
	}
}

// ---- small pieces ----

// fxKeyDrop is how far down a key cap on the key bar is after it was pressed: down, up a little
// too far, and back.
func fxKeyDrop(p float64) int {
	if p >= 1 {
		return 0
	}
	return int(math.Round(2.6 * math.Cos(p*math.Pi*1.5) * (1 - p)))
}

const (
	stripFreq = 34.0 // rad/s: the home strip settles in about 0.2 s
	stripDamp = 0.62 // below 1 it goes a little too far and comes back
)

// stripSpring moves x towards 0 for dt seconds; v is its speed. Small steps, so a slow frame
// can't make it jump about.
func stripSpring(x, v, dt float64) (float64, float64) {
	for left := math.Min(dt, 0.1); left > 0; left -= 0.002 {
		h := math.Min(left, 0.002)
		v += (-stripFreq*stripFreq*x - 2*stripDamp*stripFreq*v) * h
		x += v * h
	}
	if math.Abs(x) < 0.01 && math.Abs(v) < 0.2 {
		return 0, 0
	}
	return x, v
}
