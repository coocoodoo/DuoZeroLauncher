package main

// The Cardputer's keyboard as the desktop's keyboard or mouse. M5's udev rules give the built-in
// keyboard a seat of its own, so the desktop never sees it; Duo makes a virtual keyboard and
// mouse (uinput) and passes the keys on.
//
//   - Mouse: F X Z C (and the arrows) move the pointer, faster the longer they're held. 4, Enter
//     or Space clicks (hold it to drag), 5 right-clicks, 6 and 7 scroll. Tab switches to typing;
//     8 or Esc goes back to Duo.
//   - Keyboard: everything types. A tap on Esc is Esc; holding it for a second goes to the mouse.
//
// The volume, brightness, music and screenshot keys always stay Duo's.

import (
	"dslauncher/cp0"
	"sync"
	"sync/atomic"
	"time"
)

const (
	evKey    = 1
	evRel    = 2
	relX     = 0
	relY     = 1
	relWheel = 8
	btnLeft  = 0x110
	btnRight = 0x111

	kEsc   = 1
	kTab   = 15
	kEnter = 28
	kShift = 42
	kSpace = 57

	deskEscHold = time.Second
	deskTick    = 16 * time.Millisecond
)

type deskEvent struct {
	typ, code int
	val       int32
}

// deskSink is a virtual device (tests use a fake).
type deskSink interface {
	send(evs ...deskEvent) error
	close()
}

type deskInputMode int32

const (
	deskOff   deskInputMode = iota // keys go to Duo
	deskMouse                      // keys move the desktop's pointer
	deskType                       // keys type on the desktop
)

// deskInput passes keys on. key and the ticker run on their own goroutines, not the UI's.
type deskInput struct {
	mode   atomic.Int32
	lastAt atomic.Int64 // the last key passed on (Unix ms): it keeps the Cardputer awake
	failed atomic.Bool  // a virtual device stopped working

	mu      sync.Mutex
	kbd     deskSink
	mouse   deskSink
	taken   map[int]bool        // keys pressed that Duo didn't get (so it doesn't get their release)
	down    map[int][]deskEvent // a key held here -> what lets go of it on the desktop
	scroll  map[int]time.Time   // the scroll keys held, since when
	moving  map[int]time.Time   // the direction keys held, since when
	esc     *time.Timer
	ticking bool
	onMode  func() // the mode changed (redraw)
}

// deskKeys are the keys the virtual keyboard has: an ordinary US keyboard's.
func deskKeys() []int {
	var k []int
	for c := 1; c <= 111; c++ {
		k = append(k, c)
	}
	return append(k, 125, 127) // the Windows and menu keys
}

// newDeskInput makes the virtual devices.
func newDeskInput(make func(name string, keys, rels []int) (deskSink, error), onMode func()) (*deskInput, error) {
	kbd, err := make("Duo Keyboard", deskKeys(), nil)
	if err != nil {
		return nil, err
	}
	mouse, err := make("Duo Mouse", []int{btnLeft, btnRight}, []int{relX, relY, relWheel})
	if err != nil {
		kbd.close()
		return nil, err
	}
	return &deskInput{kbd: kbd, mouse: mouse, taken: map[int]bool{}, down: map[int][]deskEvent{}, moving: map[int]time.Time{},
		scroll: map[int]time.Time{}, onMode: onMode}, nil
}

func (d *deskInput) now() deskInputMode {
	if d == nil {
		return deskOff
	}
	return deskInputMode(d.mode.Load())
}

// set changes the mode; whatever is held is let go of first.
func (d *deskInput) set(m deskInputMode) {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.setLocked(m)
	d.mu.Unlock()
}

func (d *deskInput) setLocked(m deskInputMode) {
	was := deskInputMode(d.mode.Swap(int32(m)))
	for code, evs := range d.down {
		d.out(evs...)
		delete(d.down, code)
	}
	d.taken, d.moving, d.scroll = map[int]bool{}, map[int]time.Time{}, map[int]time.Time{}
	if d.esc != nil {
		d.esc.Stop()
		d.esc = nil
	}
	if m != deskOff {
		d.lastAt.Store(time.Now().UnixMilli())
	}
	if was != m && d.onMode != nil {
		d.onMode()
	}
}

// close lets go of everything and takes the virtual devices away.
func (d *deskInput) close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.onMode = nil
	d.setLocked(deskOff)
	if d.kbd != nil {
		d.kbd.close()
		d.mouse.close()
		d.kbd, d.mouse = nil, nil
	}
}

// out sends events to the device each belongs to.
func (d *deskInput) out(evs ...deskEvent) {
	if d.kbd == nil {
		return
	}
	for _, e := range evs { // one report each: Shift has to be down before its key
		to := d.kbd
		if e.typ == evRel || e.code >= btnLeft {
			to = d.mouse
		}
		if to.send(e) != nil {
			d.failed.Store(true)
		}
	}
}

// deskUS is the US key (and whether Shift) for a character of the Sym layer.
var deskUS = func() map[rune][2]int {
	m := map[rune][2]int{}
	for i, r := range "!@#$%^&*()_+" {
		m[r] = [2]int{2 + i, 1}
	}
	for r, code := range map[rune]int{'-': 12, '=': 13, '[': 26, ']': 27, ';': 39, '\'': 40, '`': 41, '\\': 43, ',': 51, '.': 52, '/': 53} {
		m[r] = [2]int{code, 0}
	}
	for r, code := range map[rune]int{'{': 26, '}': 27, ':': 39, '"': 40, '~': 41, '|': 43, '<': 51, '>': 52, '?': 53} {
		m[r] = [2]int{code, 1}
	}
	return m
}()

// deskWheel is the way keys 6 and 7 scroll.
var deskWheel = map[int]int32{7: 1, 8: -1}

// deskDirs are the direction keys: the arrows, and F X Z C.
var deskDirs = map[int][2]int{103: {0, -1}, 33: {0, -1}, 108: {0, 1}, 45: {0, 1}, 105: {-1, 0}, 44: {-1, 0}, 106: {1, 0}, 46: {1, 0}}

// duoKey: volume, brightness, music and screenshot keys stay Duo's.
func duoKey(code int) bool {
	switch code {
	case 113, 114, 115, 224, 225, 99, 210, 163, 164, 165, 166:
		return true
	}
	return false
}

// key takes a key (val 1 pressed, 0 released, 2 repeating) and says whether it was passed on
// (Duo then doesn't get it).
func (d *deskInput) key(code, val int) bool {
	if d.now() == deskOff || duoKey(code) {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	m := deskInputMode(d.mode.Load())
	if m == deskOff {
		return false
	}
	d.lastAt.Store(time.Now().UnixMilli())
	if val != 1 {
		// A key that was already held when the keys became the desktop's: Duo got the press, so
		// it has to get the release, or it would go on repeating that key.
		if !d.taken[code] {
			return false
		}
		if val == 0 { // (2: the desktop repeats held keys itself)
			delete(d.taken, code)
			d.release(code)
		}
		return true
	}
	if d.taken[code] {
		return true
	}
	defer func() { // (after the key did its job: changing the mode forgets the others)
		if deskInputMode(d.mode.Load()) != deskOff {
			d.taken[code] = true
		}
	}()
	if m == deskMouse {
		d.mouseKey(code)
	} else {
		d.typeKey(code)
	}
	return true
}

func (d *deskInput) release(code int) {
	delete(d.moving, code)
	delete(d.scroll, code)
	if code == kEsc && d.esc != nil { // let go before a second: it was a tap
		d.esc.Stop()
		d.esc = nil
		d.out(deskEvent{evKey, kEsc, 1}, deskEvent{evKey, kEsc, 0})
		return
	}
	if evs, ok := d.down[code]; ok {
		d.out(evs...)
		delete(d.down, code)
	}
}

func (d *deskInput) mouseKey(code int) {
	button := func(b int) {
		d.out(deskEvent{evKey, b, 1})
		d.down[code] = []deskEvent{{evKey, b, 0}}
	}
	if _, ok := deskDirs[code]; ok {
		d.moving[code] = time.Now()
		d.move(1) // at once: a tap is a nudge of a pixel or two
		d.startTick()
		return
	}
	switch code {
	case 5, kEnter, 96, kSpace: // the key 4
		button(btnLeft)
	case 6:
		button(btnRight)
	case 7, 8:
		d.scroll[code] = time.Now()
		d.out(deskEvent{evRel, relWheel, deskWheel[code]})
		d.startTick()
	case kTab:
		d.setLocked(deskType)
	case 9, kEsc:
		d.setLocked(deskOff)
	}
}

func (d *deskInput) typeKey(code int) {
	if code == kEsc {
		var t *time.Timer
		t = time.AfterFunc(deskEscHold, func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			if d.esc == t { // still held
				d.setLocked(deskMouse)
			}
		})
		d.esc = t
		return
	}
	if r, ok := cp0.SymFor(code); ok { // the Sym layer's codes are the Cardputer's own
		us, ok := deskUS[r]
		if !ok {
			return
		}
		if us[1] == 1 {
			d.out(deskEvent{evKey, kShift, 1}, deskEvent{evKey, us[0], 1})
			d.down[code] = []deskEvent{{evKey, us[0], 0}, {evKey, kShift, 0}}
			return
		}
		code2 := us[0]
		d.out(deskEvent{evKey, code2, 1})
		d.down[code] = []deskEvent{{evKey, code2, 0}}
		return
	}
	if !cp0.KnownKey(code) || code > 111 {
		return
	}
	d.out(deskEvent{evKey, code, 1})
	d.down[code] = []deskEvent{{evKey, code, 0}}
}

// deskSpeed is how many pixels the pointer moves per tick after a direction was held for t:
// fine at first, then fast enough to cross the screen in about a second and a half.
func deskSpeed(t time.Duration) int {
	switch s := t.Seconds(); {
	case s < 0.15:
		return 1
	case s < 0.9:
		return 2 + int((s-0.15)*16)
	}
	return 15
}

// startTick starts the ticker, if it isn't running.
func (d *deskInput) startTick() {
	if !d.ticking {
		d.ticking = true
		go d.tick()
	}
}

// move moves the pointer one step.
func (d *deskInput) move(most int) {
	dx, dy := 0, 0
	now := time.Now()
	for code, since := range d.moving {
		n := min(deskSpeed(now.Sub(since)), most)
		dir := deskDirs[code]
		dx += dir[0] * n
		dy += dir[1] * n
	}
	if dx != 0 {
		d.out(deskEvent{evRel, relX, int32(dx)})
	}
	if dy != 0 {
		d.out(deskEvent{evRel, relY, int32(dy)})
	}
}

// tick moves the pointer, and scrolls, for as long as a key for it is held.
func (d *deskInput) tick() {
	t := time.NewTicker(deskTick)
	defer t.Stop()
	for n := 0; ; n++ {
		<-t.C
		d.mu.Lock()
		if len(d.moving)+len(d.scroll) == 0 || deskInputMode(d.mode.Load()) != deskMouse {
			d.ticking = false
			d.mu.Unlock()
			return
		}
		d.move(1 << 10)
		for code, since := range d.scroll {
			if n%5 == 0 && time.Since(since) > 350*time.Millisecond {
				d.out(deskEvent{evRel, relWheel, deskWheel[code]})
			}
		}
		d.mu.Unlock()
	}
}
