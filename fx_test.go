package main

import (
	"dslauncher/cp0"
	"fmt"
	"math"
	"path/filepath"
	"testing"
	"time"
)

// fxClock is a clock that tests move by hand.
type fxClock struct{ t time.Time }

func (c *fxClock) add(d time.Duration) { c.t = c.t.Add(d) }

// fxApp is an app that animates, on a hand-moved clock.
func fxApp(t *testing.T) (*App, *Home, *fxClock) {
	t.Helper()
	a, h := touchApp(t, 12)
	c := &fxClock{time.Now()}
	a.fx.on, a.fx.now = true, func() time.Time { return c.t }
	for i := 0; i < 60; i++ { // let the home screen settle
		h.last = time.Now().Add(-33 * time.Millisecond)
		a.draw()
	}
	return a, h, c
}

// paint is a screen of one colour with a vertical line at x 160, a horizontal one at y 70, and a
// box if box is set.
type paint struct {
	c, line uint16
	box     bool
	bar     bool
}

func (v *paint) Key(a *App, k cp0.Key) {}
func (v *paint) Bar(a *App) []BarItem {
	if v.bar {
		return []BarItem{}
	}
	return nil
}
func (v *paint) Draw(a *App) {
	px := a.g.s.Px
	for i := range px {
		px[i] = v.c
	}
	for y := 0; y < H; y++ {
		px[y*W+160] = v.line
	}
	for x := 0; x < W; x++ {
		px[70*W+x] = v.line
	}
	if v.box {
		a.g.dsAlert(60, 40, 200, 60)
	}
}

const (
	tRed   = 0xF800
	tGreen = 0x07E0
	tBlue  = 0x001F
	tWhite = 0xFFFF
)

// lineAt is the x of the pixel most like want in row y.
func lineAt(px []uint16, y int, want uint16) int {
	best, at := 1<<30, -1
	for x := 0; x < W; x++ {
		c := px[y*W+x]
		d := func(sh, m int) int {
			v := (int(c>>sh)&m - int(want>>sh)&m) * 64 / (m + 1)
			return v * v
		}
		if n := d(11, 31) + d(5, 63) + d(0, 31); n < best {
			best, at = n, x
		}
	}
	return at
}

// The fast blend is the plain one, pixel for pixel.
func TestFxBlend(t *testing.T) {
	plain := func(a, b uint16, k int) uint16 {
		ch := func(sh, m int) uint16 {
			return uint16((int(a>>sh)&m*(32-k)+int(b>>sh)&m*k)/32) << sh
		}
		return ch(11, 31) | ch(5, 63) | ch(0, 31)
	}
	for _, b := range []uint16{0, tWhite, tRed, tGreen, tBlue, 0x1234, 0xABCD} {
		for k := 0; k <= 32; k++ {
			for a := 0; a < 1<<16; a++ {
				if got, want := fxBlend(uint16(a), b, uint32(k)), plain(uint16(a), b, k); got != want {
					t.Fatalf("%04x %04x %d: %04x, want %04x", a, b, k, got, want)
				}
			}
		}
	}
}

func TestFxCurves(t *testing.T) {
	for _, more := range []float64{2, 2.4, 2.6, 3.2} {
		most := 0.0
		for p := 0.0; p <= 1; p += 0.01 {
			most = max(most, springOut(p, more))
		}
		if math.Abs(springOut(0, more)) > 1e-9 || math.Abs(springOut(1, more)-1) > 1e-9 {
			t.Errorf("%v: from %v to %v", more, springOut(0, more), springOut(1, more))
		}
		if most < 1.08 || most > 1.35 { // a bounce you can see, not a wobble
			t.Errorf("%v goes to %.2f", more, most)
		}
	}
	hi, lo := 0.0, 0.0
	for p := 0.0; p < 1; p += 0.01 {
		hi, lo = max(hi, bandPull(p)), min(lo, bandPull(p))
	}
	if hi < 0.6 || hi > 1 || lo > -0.02 || lo < -0.3 || math.Abs(bandPull(0.999)) > 0.08 || bandPull(0) != 0 {
		t.Errorf("the rubber band goes to %.2f and %.2f, and ends at %.3f", hi, lo, bandPull(0.999))
	}
	for _, d := range []time.Duration{fxSlideTime, fxPopTime, fxShrinkTime, fxBandTime, fxSelTime, fxKeyTime} {
		if d >= 200*time.Millisecond {
			t.Errorf("%v is too slow: everything stays under 0.2 s", d)
		}
	}
	// key caps stay on the screen: they're drawn from y 144 to 166
	for p := 0.0; p <= 1.2; p += 0.01 {
		if d := fxKeyDrop(p); d > 3 || d < -3 {
			t.Errorf("a key cap moves %d px", d)
		}
	}
	if fxKeyDrop(1) != 0 {
		t.Error("the key cap doesn't end in its place")
	}
}

// Opening comes from the right, going back from the left; both go a little too far, and end
// exactly where they should. The title and the key bar stay put.
func TestFxSlide(t *testing.T) {
	a, _, c := fxApp(t)
	one, two := &paint{tBlue, tBlue, false, true}, &paint{0x2104, tWhite, false, true}
	a.push(one)
	a.draw()
	c.add(time.Second)
	a.draw()
	run := func(what string, sign int, line uint16) {
		t.Helper()
		a.draw() // the change is noticed
		far, over := 0, 0
		for e := time.Duration(0); e < fxSlideTime; e += 8 * time.Millisecond {
			if e > 70*time.Millisecond { // solid by then
				off := (lineAt(a.scr.Px, 40, line) - 160) * sign
				far, over = max(far, off), min(over, off)
			}
			if !a.animating() {
				t.Fatalf("%s: stopped moving after %v", what, e)
			}
			c.add(8 * time.Millisecond)
			a.draw()
		}
		c.add(8 * time.Millisecond)
		a.draw()
		if over > -2 || over < -14 {
			t.Errorf("%s: went %d px too far, want a little", what, -over)
		}
		if a.fx.kind != fxNone || lineAt(a.scr.Px, 40, line) != 160 {
			t.Errorf("%s: ended with the line at %d", what, lineAt(a.scr.Px, 40, line))
		}
	}
	bar := append([]uint16(nil), a.scr.Px[132*W:]...)
	a.push(two)
	a.draw()
	c.add(24 * time.Millisecond)
	a.draw()
	for i, p := range a.scr.Px[132*W:] {
		if p != bar[i] {
			t.Fatalf("the key bar moved at %d,%d", i%W, 132+i/W)
		}
	}
	if x := lineAt(a.scr.Px, 40, tWhite); x <= 160 {
		t.Errorf("a new screen should come from the right, its line is at %d", x)
	}
	if a.scr.Px[5*W+10] != 0x2104 || a.scr.Px[5*W+160] != tWhite {
		t.Error("the title should be there at once")
	}
	c.add(time.Second)
	a.draw()
	a.pop()
	a.push(two) // (as it was)
	a.draw()
	c.add(time.Second)
	a.draw()

	three := &paint{0x2104, tWhite, false, true}
	a.push(three)
	run("opening", 1, tWhite)
	a.pop()
	run("going back", -1, tWhite)

	// a page inside one screen, from above
	a.slide(0, -1)
	a.draw()
	c.add(40 * time.Millisecond)
	a.draw()
	if a.fx.kind != fxSlide || a.fx.dy != -1 {
		t.Errorf("a page inside a screen: %v %d", a.fx.kind, a.fx.dy)
	}
	c.add(time.Second)
	a.draw()
	c.add(time.Second)
	a.draw()
	if a.animating() && a.fx.active() {
		t.Error("still moving")
	}
}

// With nothing moving, or with animations off, a frame is exactly what the screen drew.
func TestFxLeavesFramesAlone(t *testing.T) {
	t.Setenv("DSL_NOW", "2026-11-30 10:10:10")
	a, _, c := fxApp(t)
	a.start = time.Now().Add(time.Hour) // (nothing that blinks with the time)
	list := page("TEST", artInfo, &Row{Label: "a", Kind: rowLink}, &Row{Label: "b", Kind: rowToggle}, &Row{Label: "c"})
	for _, v := range []View{list, &Confirm{title: "T", msg: "Some text"}, newSettings(a)} {
		a.push(v)
		a.draw()
		c.add(50 * time.Millisecond)
		a.draw()
		c.add(time.Second)
		a.draw()
		time.Sleep(310 * time.Millisecond) // Settings' own little bounce
		a.draw()
		got := append([]uint16(nil), a.scr.Px...)
		a.fx.on = false
		a.draw()
		a.fx.on = true
		for i := range got {
			if got[i] != a.scr.Px[i] {
				t.Fatalf("%T: pixel %d,%d differs from the plain frame", v, i%W, i/W)
			}
		}
	}
	// off: nothing ever moves
	a.fx.on = false
	a.pop()
	a.slide(1, 0)
	a.fx.band("UP")
	a.draw()
	if a.fx.active() || a.fx.kind != fxNone || a.selOffset(a.top(), 1, 0, 10) != 0 {
		t.Error("it moves though it's off")
	}
}

// Boxes pop in a little too big, and shrink away when they close. A box whose YES opens a screen
// slides to it instead.
func TestFxBoxes(t *testing.T) {
	a, _, c := fxApp(t)
	base := &paint{tGreen, tGreen, false, true}
	a.push(base)
	a.draw()
	c.add(time.Second)
	a.draw()
	a.push(&paint{tGreen, tGreen, true, true})
	a.draw()
	if a.fx.kind != fxPop {
		t.Fatalf("a box should pop in: %v", a.fx.kind)
	}
	width := func() int { // how wide the box is in its middle row: its pixels aren't green
		n := 0
		for x := 0; x < W; x++ {
			if a.scr.Px[69*W+x]>>5&63 < 24 {
				n++
			}
		}
		return n
	}
	first, most := 0, 0
	for e := 0; e < 150; e += 10 {
		c.add(10 * time.Millisecond)
		a.draw()
		w := width()
		if e == 60 {
			first = w
		}
		most = max(most, w)
	}
	c.add(time.Second)
	a.draw()
	if end := width(); end < 190 || end > 200 || most <= end || first == 0 {
		t.Errorf("the box ends %d px wide, was at most %d", end, most)
	}
	a.pop()
	a.draw()
	if a.fx.kind != fxShrink {
		t.Errorf("closing it should shrink it: %v", a.fx.kind)
	}
	c.add(60 * time.Millisecond)
	a.draw()
	c.add(time.Second)
	a.draw()
	for i, p := range a.scr.Px[:132*W] {
		if p != tGreen {
			t.Fatalf("something of the box stayed at %d,%d", i%W, i/W)
		}
	}
	// YES opens a screen
	a.push(&paint{tGreen, tGreen, true, true})
	a.draw()
	c.add(time.Second)
	a.draw()
	a.pop()
	a.push(&paint{tBlue, tBlue, false, true})
	a.draw()
	if a.fx.kind != fxSlide || a.fx.dx != 1 {
		t.Errorf("a screen opened from a box: %v %d", a.fx.kind, a.fx.dx)
	}
	// one box after another pops, and real dialogs say where their box is
	c.add(time.Second)
	a.draw()
	for i := 0; i < 2; i++ {
		confirm(a, "T", "Text", func() {})
		a.draw()
		if a.fx.kind != fxPop || a.fx.box.w < 100 {
			t.Errorf("dialog %d: %v %+v", i, a.fx.kind, a.fx.box)
		}
		c.add(40 * time.Millisecond)
		a.draw()
	}
}

// Any box can come up over any other (the battery alert over a question, say). Four of them drew
// "the screen below the top", which is themselves once something is over them: Duo crashed.
func TestBoxesOverBoxes(t *testing.T) {
	boxes := map[string]func() View{
		"question": func() View { return &Confirm{title: "T", msg: "Text", yes: func() {}} },
		"battery":  func() View { return &BatteryAlert{pct: 5, critical: true, at: time.Now()} },
		"menu":     func() View { return &PopMenu{title: "M", items: []menuItem{{label: "One"}, {label: "Two"}}} },
		"pairing":  func() View { return &LinkPair{stereo: "Radio", code: "1234", cancel: func() {}} },
		"display":  func() View { return &DeskAsk{until: time.Now().Add(time.Minute)} },
		"car":      func() View { return &CarAsk{ssid: "Car", until: time.Now().Add(time.Minute)} },
	}
	a, _, c := fxApp(t)
	for lower, under := range boxes {
		for upper, over := range boxes {
			a.stack = a.stack[:1]
			a.push(under())
			a.draw()
			a.push(over())
			a.draw()
			c.add(60 * time.Millisecond)
			a.draw()
			if len(a.stack) != 3 {
				t.Errorf("%s over %s: %d screens", upper, lower, len(a.stack))
			}
		}
	}
	for _, box := range boxes { // and all of them at once
		a.push(box())
	}
	a.draw()
	// the screen below is still drawn around them: the title bar isn't left black
	if a.scr.Px[8*W+300] == 0 {
		t.Error("nothing is drawn below the boxes")
	}
}

// Keys never wait. A change while something moves goes on from what's on the screen.
func TestFxNeverBlocks(t *testing.T) {
	a, _, c := fxApp(t)
	l := page("TEST", artInfo)
	for i := 0; i < 20; i++ {
		l.Rows = append(l.Rows, &Row{Label: fmt.Sprint(i), Kind: rowAction})
	}
	a.push(l)
	a.draw()
	for i := 1; i <= 10; i++ { // ten keys, 5 ms apart, all during the slide
		a.dispatch(cp0.Key{Name: "DOWN"})
		if l.Sel != i {
			t.Fatalf("key %d was held up: row %d", i, l.Sel)
		}
		c.add(5 * time.Millisecond)
		a.draw()
	}
	before := append([]uint16(nil), a.scr.Px...)
	a.push(&paint{tBlue, tRed, false, true})
	a.draw() // at its very start: still what was there, so nothing jumps
	for y := barH; y < 132; y++ {
		for x := 0; x < W; x++ {
			if a.scr.Px[y*W+x] != before[y*W+x] {
				t.Fatalf("jumped at %d,%d", x, y)
			}
		}
	}
}

// Locking shows at once, whatever is on top, and nothing that was open can be seen afterwards.
func TestFxLockHidesEverything(t *testing.T) {
	const secret = 0xF81F
	for _, alert := range []bool{false, true} {
		a, _, c := fxApp(t)
		a.cfg.PIN = "1234"
		a.push(&paint{secret, secret, false, true})
		a.draw()
		c.add(30 * time.Millisecond) // it's still sliding in
		a.draw()
		a.fx.band("UP")
		a.lock()
		if alert { // a low battery alert comes up over the lock screen before the next frame
			a.push(&BatteryAlert{pct: 5, critical: true, at: time.Now()})
		}
		clean := func(what string, px []uint16) {
			t.Helper()
			for i, p := range px {
				if r, g, b := p>>11, p>>5&63, p&31; r > 20 && b > 20 && g < 20 {
					t.Fatalf("alert %v: the open screen shows %s, at %d,%d (%04x)", alert, what, i%W, i/W, p)
				}
			}
		}
		for i := 0; i < 15; i++ {
			a.draw()
			clean("on the lock screen", a.scr.Px)
			c.add(12 * time.Millisecond)
		}
		clean("in what's kept", a.fx.old)
		clean("in what's kept", a.fx.last)
	}
}

// The end of a list stretches the screen from that end, once, and springs back. Nothing is
// left empty, and nothing else does it.
func TestFxRubberBand(t *testing.T) {
	a, _, c := fxApp(t)
	l := page("TEST", artInfo, &Row{Label: "a", Kind: rowLink}, &Row{Label: "b", Kind: rowSlider, Num: 10, Max: 10})
	a.push(l)
	a.draw()
	c.add(time.Second)
	a.draw()
	a.dispatch(cp0.Key{Name: "DOWN"}) // not the end
	if a.fx.progress(a.fx.bandAt, fxBandTime) < 1 {
		t.Error("stretched in the middle of a list")
	}
	a.dispatch(cp0.Key{Name: "DOWN"})
	if a.fx.bandY != 1 || a.fx.progress(a.fx.bandAt, fxBandTime) != 0 {
		t.Fatalf("the end should stretch: %d %d", a.fx.bandX, a.fx.bandY)
	}
	at := a.fx.bandAt
	c.add(40 * time.Millisecond)
	a.dispatch(cp0.Key{Name: "DOWN"}) // held: doesn't start over each time
	if a.fx.bandAt != at {
		t.Error("a held key started it over")
	}
	c.add(time.Second)
	a.dispatch(cp0.Key{Name: "RIGHT"}) // a slider at its end, with the sounds off
	if a.fx.bandX != 1 {
		t.Errorf("a slider's end: %d %d", a.fx.bandX, a.fx.bandY)
	}
	c.add(time.Second)
	a.dispatch(cp0.Key{Code: 7}) // and with MORE on the key bar (the key 6)
	if a.fx.bandX != 1 || a.fx.progress(a.fx.bandAt, fxBandTime) != 0 {
		t.Error("MORE at the end should stretch too")
	}

	// the stretch itself: held at the end, pulled out from there
	c.add(time.Second)
	v := &paint{tBlue, tRed, false, true}
	a.push(v)
	a.draw()
	c.add(time.Second)
	a.draw()
	for _, x := range []struct {
		key  string
		dir  int
		side bool
	}{{"UP", 1, false}, {"DOWN", -1, false}, {"LEFT", 1, true}, {"RIGHT", -1, true}} {
		bar := append([]uint16(nil), a.scr.Px[132*W:]...)
		a.fx.band(x.key)
		most := 0
		for e := 0; e < 190; e += 10 {
			c.add(10 * time.Millisecond)
			a.draw()
			where := -1
			if x.side {
				where = lineAt(a.scr.Px, 40, tRed) - 160
			} else {
				for y := barH; y < 132; y++ {
					if a.scr.Px[y*W+40] == tRed {
						where = y - 70
						break
					}
				}
			}
			if where*x.dir > most {
				most = where * x.dir
			}
			for y := barH; y < 132; y++ {
				for px := 0; px < W; px += 7 {
					if p := a.scr.Px[y*W+px]; p != tBlue && p != tRed {
						t.Fatalf("%s: %04x at %d,%d isn't from the screen", x.key, p, px, y)
					}
				}
			}
			if a.scr.Px[8*W+160] != tRed {
				t.Fatalf("%s moved the title", x.key)
			}
			for i, p := range a.scr.Px[132*W:] {
				if p != bar[i] {
					t.Fatalf("%s moved the key bar", x.key)
				}
			}
		}
		if most < 2 || most > 9 {
			t.Errorf("%s moved the middle %d px", x.key, most)
		}
		c.add(time.Second)
		a.draw()
		if a.scr.Px[70*W+40] != tRed || lineAt(a.scr.Px, 40, tRed) != 160 || a.fx.active() {
			t.Errorf("%s didn't spring back", x.key)
		}
	}
}

// The highlight springs from row to row, never so far that the chosen text can't be read.
func TestFxHighlight(t *testing.T) {
	a, _, c := fxApp(t)
	one, two := &paint{}, &paint{}
	a.push(one)
	if a.selOffset(one, 0, 0, 12) != 0 {
		t.Error("a list that just opened has nowhere to come from")
	}
	first := a.selOffset(one, 1, 0, 12)
	if first != -fxSelMax {
		t.Errorf("down one row should start above: %d", first)
	}
	over := 0
	for e := time.Duration(0); e < fxSelTime; e += 5 * time.Millisecond {
		c.add(5 * time.Millisecond)
		o := a.selOffset(one, 1, 0, 12)
		if o > fxSelMax || o < -fxSelMax {
			t.Fatalf("%d px away", o)
		}
		over = max(over, o)
	}
	if over < 1 || a.selOffset(one, 1, 0, 12) != 0 {
		t.Errorf("went %d px too far, ended %d off", over, a.selOffset(one, 1, 0, 12))
	}
	if a.selOffset(one, 9, 0, 12) != -fxSelMax || a.selOffset(one, 0, 0, 12) != fxSelMax {
		t.Error("jumps (the list wrapping) should be short hops")
	}
	c.add(time.Second)
	if a.selOffset(one, 5, 5, 12); a.selOffset(one, 6, 6, 12) == 0 {
		t.Error("scrolling a list should show too")
	}
	// a menu over a list: the list below doesn't disturb it
	c.add(time.Second)
	a.push(two)
	a.selOffset(two, 0, 0, 12)
	if a.selOffset(one, 3, 0, 12) != 0 {
		t.Error("the list below shouldn't move")
	}
	if a.selOffset(two, 1, 0, 12) == 0 {
		t.Error("the list below stopped the menu")
	}
}

// The home strip springs: a little past, back, and still within about a quarter of a second.
func TestStripSpring(t *testing.T) {
	for _, from := range []float64{1, -1, 3, -5} {
		x, v, over, done := from, 0.0, 0.0, 0.0
		for i := 1; i <= 120; i++ {
			x, v = stripSpring(x, v, 1.0/60)
			over = max(over, -x/from)
			if x == 0 && v == 0 {
				done = float64(i) / 60
				break
			}
		}
		if over < 0.03 || over > 0.15 || done == 0 || done > 0.36 {
			t.Errorf("from %v: %.0f%% past, settled after %.2f s", from, over*100, done)
		}
	}
	for _, dt := range []float64{0, 0.1, 5, 1e9} { // slow frames: no explosion
		x, v := 1.0, 0.0
		for i := 0; i < 50; i++ {
			if x, v = stripSpring(x, v, dt); math.IsNaN(x) || math.Abs(x) > 2 {
				t.Fatalf("dt %v: %v", dt, x)
			}
		}
	}
	a, h, _ := fxApp(t)
	h.move(a, 1)
	if !h.Animating(a) {
		t.Error("should move")
	}
	for i := 0; i < 40; i++ {
		h.last = time.Now().Add(-16 * time.Millisecond)
		a.draw()
	}
	if h.slide != 0 || h.slideV != 0 {
		t.Errorf("didn't settle: %v %v", h.slide, h.slideV)
	}
}

// The pages inside screens slide the right way, and the setting works at once and is kept.
func TestFxPagesAndSetting(t *testing.T) {
	a, _, c := fxApp(t)
	want := func(what string, dx, dy int) {
		t.Helper()
		if !a.fx.want || a.fx.wantX != dx || a.fx.wantY != dy {
			t.Errorf("%s: %v %d,%d, want %d,%d", what, a.fx.want, a.fx.wantX, a.fx.wantY, dx, dy)
		}
		a.draw()
		c.add(time.Second)
		a.draw()
	}
	s := newSettings(a)
	a.push(s)
	a.draw()
	c.add(time.Second)
	a.draw()
	s.sel = tilesPerPage - 1
	s.Key(a, cp0.Key{Name: "RIGHT"})
	want("Settings, next page", 1, 0)
	s.Key(a, cp0.Key{Name: "LEFT"})
	want("Settings, page before", -1, 0)
	s.Key(a, cp0.Key{Name: "LEFT"})
	if a.fx.want {
		t.Error("the same page shouldn't slide")
	}

	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	b := &FileBrowser{dir: dir, marks: map[string]bool{}}
	b.go_(a, sub)
	want("into a folder", 1, 0)
	b.go_(a, dir)
	want("out of a folder", -1, 0)
	b.go_(a, dir)
	if a.fx.want {
		t.Error("the same folder shouldn't slide")
	}

	v := &MusicLib{}
	a.musicLib = v
	v.push(a, &libPage{title: "A", build: func(*App, []*musicSong) []libRow { return nil }})
	if a.fx.want {
		t.Error("the library's first page comes with its screen")
	}
	v.push(a, &libPage{title: "B", build: func(*App, []*musicSong) []libRow { return nil }})
	want("into a library page", 1, 0)
	v.back(a)
	want("back", -1, 0)

	if !loadConfig().Anim {
		t.Error("animations should be on at first")
	}
	var row *Row
	for _, r := range screenPage(a).(*RowList).Rows {
		if r.Label == "Animations" {
			row = r
		}
	}
	if row == nil || !row.On {
		t.Fatal("no Animations setting")
	}
	a.slide(1, 0)
	a.draw()
	row.On = false
	row.Do(a, row)
	a.draw()
	if a.fx.active() || a.fx.on || loadConfig().Anim {
		t.Error("turning it off should stop everything at once, and be kept")
	}
}

// TestFxFilm saves pictures of the animations half-way (DSL_DOC_SHOTS=<dir>).
func TestFxFilm(t *testing.T) {
	a, h, c := fxApp(t)
	if a.simShots == "" {
		t.Skip("set DSL_DOC_SHOTS")
	}
	t.Setenv("DSL_NOW", "2026-11-30 22:48:00")
	a.status.Battery = 86
	film := func(name string, at ...int) {
		a.draw()
		last := 0
		for _, ms := range at {
			c.add(time.Duration(ms-last) * time.Millisecond)
			last = ms
			a.draw()
			a.saveShot(fmt.Sprintf("fx-%s-%03d", name, ms))
		}
		c.add(time.Second)
		a.draw()
	}
	a.toastTill = time.Time{}
	a.draw()
	l := screenPage(a).(*RowList)
	a.push(l)
	film("open", 20, 45, 75, 110)
	a.dispatch(cp0.Key{Name: "UP"})
	film("band", 20, 40, 90, 140)
	a.dispatch(cp0.Key{Name: "DOWN"})
	film("row", 10, 40, 70, 110)
	confirm(a, "TURN OFF?", "Shut the Cardputer down now?", func() {})
	film("pop", 20, 45, 75, 110)
	a.pop()
	film("shrink", 15, 40, 65, 90)
	a.pop()
	film("back", 20, 45, 75, 110)
	h.showRecent(a, true)
	a.toastTill = time.Time{}
}

// What the animations cost on top of drawing the screen (run on the Cardputer).
func benchFx(b *testing.B, start func(a *App, i int)) {
	px := make([]uint16, W*H)
	for i := range px {
		px[i] = uint16(i * 7)
	}
	now := time.Now()
	a := &App{stack: []View{&paint{}}}
	a.fx.on, a.fx.now = true, func() time.Time { return now }
	a.fx.before(px)
	a.fx.after(a, px, fxRect{}, true)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		start(a, i)
		a.fx.start = now.Add(-40 * time.Millisecond)
		a.fx.before(px)
		a.fx.transition(px, fxRect{30, 20, 260, 100})
		a.fx.stretch(px, true)
	}
}

func BenchmarkFxNothing(b *testing.B) { benchFx(b, func(a *App, i int) {}) }
func BenchmarkFxSlide(b *testing.B) {
	benchFx(b, func(a *App, i int) { a.fx.kind, a.fx.dx, a.fx.bottom = fxSlide, 1, 132 })
}
func BenchmarkFxPop(b *testing.B) { benchFx(b, func(a *App, i int) { a.fx.kind = fxPop }) }
func BenchmarkFxBand(b *testing.B) {
	benchFx(b, func(a *App, i int) { a.fx.bandAt, a.fx.bandX = a.fx.clock().Add(-40*time.Millisecond), 1 })
}
