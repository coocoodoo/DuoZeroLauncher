package main

// Touch over Duo Link. The stereo sends where fingers are on the picture (TOUCH messages, in
// the Cardputer's own pixels); Duo decides what that means for the screen in front:
//
//   - home: the strip follows the finger and glides on after a flick; a tap on an app chooses
//     it, on the chosen one opens it; up shows the recent apps, down all of them; a tap on the
//     clock swaps in the calendar
//   - lists: dragging moves the list with the finger, a tap uses a row
//   - photos: a swipe to the left brings the next one in from the right
//   - anything else in Duo, and other apps: a swipe is an arrow key as soon as it is clear which
//     way it goes (not when the finger lifts); a double tap is Enter, except where text is typed
//
// The key bar at the bottom isn't handled here: the stereo's app presses keys 4-8 itself.

import (
	"dslauncher/cp0"
	"math"
	"sync"
	"time"
)

const (
	touchDown = iota
	touchMove
	touchUp
	touchCancel
)

const (
	touchSlop   = 5.0 // px a finger may wander and still be tapping
	touchSwipe  = 14.0
	touchAppMin = 24.0 // px for an arrow key in other apps
	touchTap    = 500 * time.Millisecond
	touchDouble = 400 * time.Millisecond
	touchFresh  = time.Second // how long after the last touch Duo keeps drawing quickly
)

type touchEvent struct {
	act  int
	x, y float64
	at   time.Time
}

// touchQueue hands touches from the connection's goroutine to the UI thread. Moves that haven't
// been looked at yet are merged, so a slow frame never leaves the picture behind the finger.
type touchQueue struct {
	mu sync.Mutex
	ev []touchEvent
}

func (q *touchQueue) add(e touchEvent) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if n := len(q.ev); n > 0 && e.act == touchMove && q.ev[n-1].act == touchMove {
		q.ev[n-1] = e
		return
	}
	if len(q.ev) < 64 || e.act == touchUp || e.act == touchCancel {
		q.ev = append(q.ev, e)
	}
}

func (q *touchQueue) take() []touchEvent {
	q.mu.Lock()
	defer q.mu.Unlock()
	ev := q.ev
	q.ev = nil
	return ev
}

// touchTrack follows one finger: where it started, which way it went and how fast.
type touchTrack struct {
	on             bool
	x0, y0         float64
	x, y           float64
	ax, ay         float64 // where the last arrow key was sent from
	axis           int     // 0 not clear yet, 1 sideways, 2 up or down
	used           bool    // a once-per-swipe key was sent
	t0             time.Time
	past           []touchEvent // the last tenth of a second, for the speed
	tapAt          time.Time    // the last tap, for double taps
	tapX, tapY     float64
	view           View // the screen the finger came down on
	dx             float64
	doubleTap, tap bool // set by up
}

// step takes an event in and says whether the finger moved, lifted or was cancelled in a touch
// that this track is following.
func (t *touchTrack) step(e touchEvent, slop float64) bool {
	t.dx, t.tap, t.doubleTap = 0, false, false
	switch e.act {
	case touchDown:
		t.on, t.axis, t.used = true, 0, false
		t.x0, t.y0, t.x, t.y, t.ax, t.ay = e.x, e.y, e.x, e.y, e.x, e.y
		t.t0, t.past = e.at, append(t.past[:0], e)
		return true
	case touchMove, touchUp:
		if !t.on {
			return false
		}
		if t.axis == 0 {
			dx, dy := math.Abs(e.x-t.x0), math.Abs(e.y-t.y0)
			if max(dx, dy) > slop {
				t.axis = 1
				if dy > dx {
					t.axis = 2
				}
			}
		}
		t.dx = e.x - t.x
		t.x, t.y = e.x, e.y
		if e.act == touchMove {
			t.past = append(t.past, e)
			for len(t.past) > 2 && e.at.Sub(t.past[0].at) > 100*time.Millisecond {
				t.past = t.past[1:]
			}
			return true
		}
		t.on = false
		if t.axis == 0 && e.at.Sub(t.t0) < touchTap {
			t.tap = true
			near := math.Hypot(e.x-t.tapX, e.y-t.tapY) < 24
			if near && e.at.Sub(t.tapAt) < touchDouble {
				t.doubleTap = true
				t.tapAt = time.Time{}
			} else {
				t.tapAt, t.tapX, t.tapY = e.at, e.x, e.y
			}
		}
		return true
	case touchCancel:
		was := t.on
		t.on = false
		return was
	}
	return false
}

// speed is how fast the finger was going sideways when it lifted at now, in px a second (0 when
// it stopped first).
func (t *touchTrack) speed(now time.Time) float64 {
	n := len(t.past)
	if n < 2 || now.Sub(t.past[n-1].at) > 80*time.Millisecond {
		return 0
	}
	dt := t.past[n-1].at.Sub(t.past[0].at).Seconds()
	if dt < 0.005 {
		return 0
	}
	return (t.past[n-1].x - t.past[0].x) / dt
}

// swipeKey is the arrow key code for a move of dx, dy along the track's axis.
func swipeKey(axis int, d float64) int {
	switch {
	case axis == 1 && d < 0:
		return 105
	case axis == 1:
		return 106
	case d < 0:
		return 103
	}
	return 108
}

var arrowNames = map[int]string{103: "UP", 108: "DOWN", 105: "LEFT", 106: "RIGHT"}

// linkTouch takes a touch from the stereo (on the connection's goroutine).
func (a *App) linkTouch(act, x, y int) {
	e := touchEvent{act: act, x: float64(x), y: float64(y), at: time.Now()}
	if a.appRunning.Load() {
		a.appTouchEvent(e)
		return
	}
	a.touchQ.add(e)
	if rk, ok := a.keys.(realKeys); ok {
		rk.k.Inject(0, 0) // no key: just wakes the main loop now, not at its next turn
	}
}

// appTouchEvent: another app has the screen, so touches become keys for it.
func (a *App) appTouchEvent(e touchEvent) {
	a.appTouchMu.Lock()
	defer a.appTouchMu.Unlock()
	t := &a.appTouch
	if !t.step(e, touchSlop) {
		return
	}
	press := func(code int) {
		a.linkKey(code, true)
		a.linkKey(code, false)
	}
	switch {
	case t.doubleTap:
		press(28) // Enter
	case t.on && !t.used && t.axis == 1 && math.Abs(t.x-t.x0) > touchAppMin:
		t.used = true
		press(swipeKey(1, t.x-t.x0))
	case t.on && !t.used && t.axis == 2 && math.Abs(t.y-t.y0) > touchAppMin:
		t.used = true
		press(swipeKey(2, t.y-t.y0))
	}
}

// touchHot: a finger is on the picture or just was. Duo draws up to 60 frames a second then.
func (a *App) touchHot() bool { return a.touch.on || time.Since(a.touchAt) < touchFresh }

// handleTouches runs the waiting touches (on the UI thread).
func (a *App) handleTouches() {
	for _, e := range a.touchQ.take() {
		a.handleTouch(e)
	}
}

// Tapper screens can be tapped; Tap says whether something was there.
type Tapper interface {
	Tap(a *App, x, y int) bool
}

// dragStyle says what dragging does on a screen without its own handling. flipX/flipY: the
// content follows the finger, so the key is the opposite way (drag up = DOWN). stepX/stepY: px
// per key press; 0 is one press per swipe.
type dragStyle struct {
	flipX, flipY bool
	stepX, stepY float64
}

func dragFor(v View) dragStyle {
	switch v := v.(type) {
	case *PhotoView:
		if v.zoom > 0 {
			return dragStyle{true, true, 12, 12} // panning
		}
		return dragStyle{flipX: true}
	case *Settings, *PhotoGrid, *ColorPick: // a grid: the selection goes where the finger goes
		return dragStyle{false, false, 44, 36}
	case *RowList: // sideways is less / more on a slider
		return dragStyle{false, true, 14, 17}
	case *MusicQueue, *MusicFiles:
		return dragStyle{false, true, 0, 12}
	case *MusicLib: // swiping to the right goes back a page
		return dragStyle{true, true, 0, 12}
	case *MusicNow, *VideoView: // sideways seeks, up is louder
		return dragStyle{false, false, 20, 14}
	}
	return dragStyle{false, true, 0, 14}
}

// typesText: letters and Enter go into text on this screen, so a tap must not press Enter.
func typesText(v View) bool {
	if t, ok := v.(interface{ typing() bool }); ok {
		return t.typing()
	}
	_, ok := v.(TextView)
	return ok
}

func (a *App) handleTouch(e touchEvent) {
	a.lastKey, a.touchAt, a.dirty = e.at, e.at, true
	t := &a.touch
	if a.dimLevel > 0 || a.busy() != "" { // a tap wakes the screen; nothing to touch while busy
		if t.on {
			a.endDrag()
			t.on = false
		}
		if a.dimLevel > 0 && e.act == touchDown {
			a.wake()
		}
		return
	}
	if e.act == touchDown {
		a.endDrag() // the last finger's, if its release got lost
		t.view = a.top()
	} else if t.on && a.top() != t.view { // another screen came up under the finger
		a.endDrag()
		t.on = false
		return
	}
	if !t.step(e, touchSlop) {
		return
	}
	if h, ok := t.view.(*Home); ok {
		h.touch(a, t, e)
		return
	}
	if l, ok := t.view.(*Lock); ok {
		if t.tap || (t.on && !t.used && t.axis == 2 && t.y0-t.y > touchSwipe*2) { // tap or swipe up
			t.used = true
			l.Key(a, cp0.Key{Name: "TAB"})
		}
		return
	}
	if t.tap {
		if v, ok := t.view.(Tapper); ok && v.Tap(a, int(t.x), int(t.y)) {
			return
		}
		if t.doubleTap && !typesText(t.view) {
			a.dispatch(cp0.Key{Code: 28, Name: "ENTER"})
		}
		return
	}
	if !t.on || t.axis == 0 {
		return
	}
	st := dragFor(t.view)
	d, step, flip := t.x-t.ax, st.stepX, st.flipX
	if t.axis == 2 {
		d, step, flip = t.y-t.ay, st.stepY, st.flipY
	}
	once := step == 0
	if once {
		step = touchSwipe
		if t.used {
			return
		}
	}
	for n := 0; math.Abs(d) >= step && n < 12; n++ {
		dir := math.Copysign(1, d)
		d -= dir * step
		if t.axis == 1 {
			t.ax += dir * step
		} else {
			t.ay += dir * step
		}
		if flip {
			dir = -dir
		}
		code := swipeKey(t.axis, dir)
		a.dispatch(cp0.Key{Code: code, Name: arrowNames[code]})
		t.used = true
		if once || a.top() != t.view {
			return
		}
	}
}

// endDrag lets the home strip go if a finger still holds it.
func (a *App) endDrag() {
	if h, ok := a.touch.view.(*Home); ok && h.drag {
		h.release(a, 0)
	}
}

// ---- home ----

const stripStep = float64(tileW + tileG) // px from one app to the next

// touch handles a finger on the home screen.
func (h *Home) touch(a *App, t *touchTrack, e touchEvent) {
	switch {
	case e.act == touchCancel:
		if h.drag {
			h.release(a, 0)
		}
	case t.tap:
		h.tapped(a, int(t.x), int(t.y))
	case t.axis == 1:
		dx := t.dx
		if !h.drag { // make up for the first few px, before it was clear this is a swipe
			h.drag, dx = true, t.x-t.x0
		}
		h.dragBy(a, dx)
		if !t.on {
			h.release(a, t.speed(e.at))
		}
	case t.axis == 2 && t.on && !t.used && math.Abs(t.y-t.y0) > touchSwipe:
		t.used = true
		h.showRecent(a, t.y < t.y0)
	}
}

// dragBy moves the strip dx px with the finger; the app nearest the middle becomes the chosen
// one, without the strip jumping.
func (h *Home) dragBy(a *App, dx float64) {
	l := h.list(a)
	n := len(l)
	if n == 0 {
		return
	}
	h.slide += dx / stripStep
	if n == 1 {
		h.slide = max(-0.4, min(0.4, h.slide))
		return
	}
	h.settleSel(a, int(math.Round(h.slide)))
}

// settleSel moves the choice by -k and the strip's offset with it, so nothing moves on screen.
func (h *Home) settleSel(a *App, k int) {
	l := h.list(a)
	n := len(l)
	if k == 0 || n == 0 {
		return
	}
	h.sel = ((h.sel-k)%n + n) % n
	h.slide -= float64(k)
	h.key = l[h.sel].Key
	a.snd.Play("move")
}

// release lets go of the strip: it glides on at v px a second to the app it would stop nearest.
func (h *Home) release(a *App, v float64) {
	h.drag = false
	n := len(h.list(a))
	if n < 2 {
		return
	}
	glide := v / stripStep * 0.16
	most := math.Min(5, float64(n/2))
	glide = max(-most, min(most, glide))
	k := int(math.Round(h.slide + glide))
	if k == 0 {
		// a short, quick flick still moves one app on
		if math.Abs(v) > 160 {
			k = int(math.Copysign(1, v))
		} else {
			return
		}
	}
	h.settleSel(a, k)
}

// tapped: the clock swaps in the calendar; the details or the chosen app open it; another app
// is chosen; the arrows by the scroll bar move one app.
func (h *Home) tapped(a *App, x, y int) {
	e := h.cur(a)
	iy := barH + 3
	sy := iy + 55
	mid := paneRX + paneRW/2
	switch {
	case x < paneL:
		h.calendar = !h.calendar
		a.snd.Play("tick")
	case e == nil || y < iy:
	case y < iy+47:
		a.open(e)
	case y >= sy-tileRise && y < sy+tileW+2:
		d := int(math.Round(float64(x-mid)/stripStep - h.slide))
		if n := len(h.list(a)); n < 9 && (d < -n/2 || d > (n-1)/2) {
			return // nothing there
		}
		if d == 0 {
			a.open(e)
			return
		}
		h.settleSel(a, -d)
	case y >= sy+tileW+2 && x < paneRX+20:
		h.move(a, -1)
	case y >= sy+tileW+2 && x >= W-20:
		h.move(a, 1)
	}
}

// ---- taps on other screens ----

// Tap on a list: links, actions and switches are used at once. A slider or a choice is chosen
// first; then a tap either side of the knob, or on either arrow, changes it.
func (l *RowList) Tap(a *App, x, y int) bool {
	top := barH + 3
	if y < top || y >= top+rowsVisible*17 || x < 8 || x >= W-14 {
		return false
	}
	i := l.top + (y-top)/17
	if i >= len(l.Rows) {
		return false
	}
	again := i == l.Sel
	l.Sel = i
	a.dirty = true
	r := l.Rows[i]
	if r.Off {
		a.snd.Play("error")
		return true
	}
	switch r.Kind {
	case rowSlider, rowChoice:
		if !again { // the first tap only chooses: a stray one shouldn't change anything
			a.snd.Play("move")
			return true
		}
		name := "RIGHT"
		rx := 8 + (W - 22) - 7 // where drawRow ends the value
		if r.Kind == rowSlider {
			knob := rx - 122 + 4
			if r.Max > r.Min {
				knob += 82 * (r.Num - r.Min) / (r.Max - r.Min)
			}
			if x < knob {
				name = "LEFT"
			}
		} else if r.Choice >= 0 && r.Choice < len(r.Choices) {
			vw := textW(r.Choices[r.Choice], 1, false)
			if x >= rx-vw-24 && x < rx-vw/2-6 { // the left arrow
				name = "LEFT"
			}
		}
		l.Key(a, cp0.Key{Name: name})
	case rowInfo:
		if r.Do == nil {
			a.snd.Play("move")
			return true
		}
		l.Key(a, cp0.Key{Name: "ENTER"})
	default:
		l.Key(a, cp0.Key{Name: "ENTER"})
	}
	return true
}

// Tap on Settings: a tile opens.
func (s *Settings) Tap(a *App, x, y int) bool {
	col, row := (x-6)/52, (y-21)/55
	if x < 6 || y < 21 || col > 5 || row > 1 {
		return false
	}
	i := s.sel/tilesPerPage*tilesPerPage + row*6 + col
	if i >= len(s.tiles) {
		return false
	}
	s.sel, s.t0 = i, time.Now()
	s.Key(a, cp0.Key{Name: "ENTER"})
	return true
}

// musicRowAt is the list row under y on Music's lists (-1: none).
func musicRowAt(x, y, top, n int) int {
	if x < 4 || x >= W-4 || y < 22 || y >= 22+musRows*12 {
		return -1
	}
	if i := top + (y-22)/12; i < n {
		return i
	}
	return -1
}

func (v *MusicQueue) Tap(a *App, x, y int) bool {
	i := musicRowAt(x, y, v.top, len(a.musicPlayer().state().tracks))
	if i < 0 {
		return false
	}
	v.sel = i
	v.Key(a, cp0.Key{Name: "ENTER"})
	return true
}

func (v *MusicFiles) Tap(a *App, x, y int) bool {
	if y < barH+2 && x < v.backEnd+4 {
		v.Key(a, cp0.Key{Name: "LEFT"})
		return true
	}
	i := musicRowAt(x, y, v.top, len(v.names))
	if i < 0 {
		return false
	}
	v.sel = i
	v.Key(a, cp0.Key{Name: "ENTER"})
	return true
}

func (v *MusicLib) Tap(a *App, x, y int) bool {
	if y < barH+2 && x < v.backEnd+4 {
		v.Key(a, cp0.Key{Name: "LEFT"})
		return true
	}
	p := v.page()
	i := musicRowAt(x, y, p.top, len(p.rows))
	if i < 0 {
		return false
	}
	p.sel = i
	v.Key(a, cp0.Key{Name: "ENTER"})
	return true
}

// Tap on Now playing: the progress bar jumps there; the picture pauses and plays.
func (v *MusicNow) Tap(a *App, x, y int) bool {
	p := a.musicPlayer()
	st := p.state()
	if y >= musInfo+22 && y < 132 { // same bar as in Draw
		bx := 42 + 44
		bw := W - 7 - textW("0:00:00", 1, false) - 6 - bx
		if x >= bx && x < bx+bw && st.meta.dur > 0.1 {
			p.Seek(float64(x-bx)/float64(bw)*st.meta.dur - st.pos)
		}
		return true
	}
	if y >= barH && y < musInfo {
		p.Toggle()
		return true
	}
	return false
}
