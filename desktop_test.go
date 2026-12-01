package main

import (
	"dslauncher/cp0"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSink is a virtual device that writes down what it's sent.
type fakeSink struct {
	name   string
	log    *deskLog
	closed bool
}

type deskLog struct {
	mu   sync.Mutex
	evs  []string
	fail bool
}

func (l *deskLog) take() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	s := strings.Join(l.evs, " ")
	l.evs = nil
	return s
}

func (f *fakeSink) send(evs ...deskEvent) error {
	f.log.mu.Lock()
	defer f.log.mu.Unlock()
	if f.log.fail || f.closed {
		return errors.New("gone")
	}
	for _, e := range evs {
		f.log.evs = append(f.log.evs, fmt.Sprintf("%s%d:%d", map[int]string{evKey: "k", evRel: "r"}[e.typ], e.code, e.val))
	}
	return nil
}

func (f *fakeSink) close() { f.closed = true }

func newTestInput(t *testing.T) (*deskInput, *deskLog) {
	t.Helper()
	l := &deskLog{}
	d, err := newDeskInput(func(name string, keys, rels []int) (deskSink, error) { return &fakeSink{name: name, log: l}, nil }, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.close)
	return d, l
}

func press(d *deskInput, codes ...int) {
	for _, c := range codes {
		d.key(c, 1)
		d.key(c, 0)
	}
}

func TestDeskTyping(t *testing.T) {
	d, l := newTestInput(t)
	if d.key(30, 1) || l.take() != "" {
		t.Fatal("off: every key is Duo's")
	}
	d.set(deskType)
	press(d, 30, 33, 5, 28, 103) // a, f (types here, isn't an arrow), 4, Enter, Up
	if got := l.take(); got != "k30:1 k30:0 k33:1 k33:0 k5:1 k5:0 k28:1 k28:0 k103:1 k103:0" {
		t.Errorf("plain keys: %s", got)
	}
	// Shift and Ctrl are held like on any keyboard
	d.key(42, 1)
	press(d, 30)
	d.key(42, 0)
	if got := l.take(); got != "k42:1 k30:1 k30:0 k42:0" {
		t.Errorf("Shift+a: %s", got)
	}
	// Sym keys: 71 is "-" on the Cardputer, but Home's keypad 7 elsewhere; 72 "+" needs Shift
	press(d, 71, 72)
	if got := l.take(); got != "k12:1 k12:0 k42:1 k13:1 k13:0 k42:0" {
		t.Errorf("Sym keys: %s", got)
	}
	// a key the driver reports twice isn't pressed twice; volume and screenshots stay Duo's
	d.key(30, 1)
	if !d.key(30, 1) || !d.key(30, 2) {
		t.Error("repeats should be taken")
	}
	d.key(30, 0)
	if got := l.take(); got != "k30:1 k30:0" {
		t.Errorf("repeats: %s", got)
	}
	for _, c := range []int{113, 114, 115, 224, 225, 99, 210, 164} {
		if d.key(c, 1) {
			t.Errorf("key %d should stay Duo's", c)
		}
	}
	if l.take() != "" {
		t.Error("a Duo key reached the desktop")
	}
}

// Every symbol the Cardputer can type comes out the same on a US keyboard.
func TestDeskSymbols(t *testing.T) {
	usLower := map[int]rune{12: '-', 13: '=', 26: '[', 27: ']', 39: ';', 40: '\'', 41: '`', 43: '\\', 51: ',', 52: '.', 53: '/'}
	usUpper := map[int]rune{12: '_', 13: '+', 26: '{', 27: '}', 39: ':', 40: '"', 41: '~', 43: '|', 51: '<', 52: '>', 53: '?'}
	for i, r := range "!@#$%^&*()" {
		usUpper[2+i] = r
	}
	n := 0
	for code := 0; code < 128; code++ {
		r, ok := cp0.SymFor(code)
		if !ok {
			continue
		}
		n++
		us, ok := deskUS[r]
		if !ok {
			t.Errorf("%q (key %d) can't be typed", r, code)
			continue
		}
		if got := map[int]map[int]rune{0: usLower, 1: usUpper}[us[1]][us[0]]; got != r {
			t.Errorf("%q would type %q", r, got)
		}
	}
	if n < 30 {
		t.Errorf("only %d symbols", n)
	}
}

func TestDeskEsc(t *testing.T) {
	d, l := newTestInput(t)
	d.set(deskType)
	press(d, kEsc) // a tap is Esc
	if got := l.take(); got != "k1:1 k1:0" || d.now() != deskType {
		t.Errorf("tap: %q, mode %d", got, d.now())
	}
	d.key(30, 1) // held when the mode changes: let go of
	d.key(kEsc, 1)
	waitFor(t, "the mouse", 3*time.Second, func() bool { return d.now() == deskMouse })
	if got := l.take(); got != "k30:1 k30:0" {
		t.Errorf("holding Esc sent %q", got)
	}
	if d.key(kEsc, 0); l.take() != "" {
		t.Error("letting go of Esc did something")
	}
	press(d, kTab)
	if d.now() != deskType || l.take() != "" {
		t.Error("Tab should switch to typing")
	}
	d.set(deskMouse)
	press(d, kEsc)
	if d.now() != deskOff || l.take() != "" {
		t.Error("Esc should go back to Duo")
	}
	d.set(deskMouse)
	press(d, 9) // the key 8
	if d.now() != deskOff {
		t.Error("8 should go back to Duo")
	}
	if d.key(9, 0) {
		t.Error("off again: every key is Duo's")
	}
}

// The key that switched to the mouse or keyboard was pressed on Duo, so Duo must get its release:
// otherwise it repeats that key for ever.
func TestDeskReleasesGoWherePressesWent(t *testing.T) {
	d, l := newTestInput(t)
	if d.key(5, 1) { // 4, on Duo's controls
		t.Fatal("Duo should get it")
	}
	d.set(deskMouse)
	if d.key(5, 0) {
		t.Error("Duo didn't get the release of a key it saw pressed")
	}
	if got := l.take(); got != "" {
		t.Errorf("the desktop got %s", got)
	}
	if !d.key(5, 1) || !d.key(5, 0) {
		t.Error("pressed now, both are the desktop's")
	}
	if got := l.take(); got != "k272:1 k272:0" {
		t.Errorf("click: %s", got)
	}
}

func TestDeskMouse(t *testing.T) {
	d, l := newTestInput(t)
	d.set(deskMouse)
	press(d, 46) // C: one nudge to the right
	if got := l.take(); got != "r0:1" {
		t.Errorf("nudge: %s", got)
	}
	press(d, 28, 6) // Enter clicks, 5 right-clicks
	if got := l.take(); got != "k272:1 k272:0 k273:1 k273:0" {
		t.Errorf("buttons: %s", got)
	}
	press(d, 7, 8, 30) // scroll up, down; a letter does nothing
	if got := l.take(); got != "r8:1 r8:-1" {
		t.Errorf("scroll: %s", got)
	}
	// dragging: the button stays down while the pointer moves
	d.key(5, 1)
	d.key(45, 1) // X, down
	time.Sleep(400 * time.Millisecond)
	d.key(45, 0)
	d.key(5, 0)
	got := l.take()
	if !strings.HasPrefix(got, "k272:1 r1:1") || !strings.HasSuffix(got, "k272:0") || strings.Count(got, "k272") != 2 {
		t.Errorf("drag: %s", got)
	}
	moved := 0
	for _, m := range regexp.MustCompile(`r1:(\d+)`).FindAllStringSubmatch(got, -1) {
		moved += atoi(m[1])
	}
	if moved < 20 || moved > 200 {
		t.Errorf("0.4 s moved %d px", moved)
	}
	time.Sleep(60 * time.Millisecond)
	if got := l.take(); got != "" {
		t.Errorf("still moving after letting go: %s", got)
	}
	// opposite ways cancel out; leaving the mode stops everything
	d.key(105, 1)
	d.key(46, 1)
	l.take()
	time.Sleep(80 * time.Millisecond)
	d.set(deskOff)
	l.take()
	time.Sleep(80 * time.Millisecond)
	if got := l.take(); got != "" {
		t.Errorf("moving after the mode ended: %s", got)
	}
	// holding a scroll key repeats
	d.set(deskMouse)
	d.key(8, 1)
	time.Sleep(800 * time.Millisecond)
	d.key(8, 0)
	if n := strings.Count(l.take(), "r8:-1"); n < 3 || n > 12 {
		t.Errorf("held scroll key: %d steps", n)
	}
	// about a second and a half to cross a 1280-wide picture, and never slower again
	total, last := 0, 0
	for at := time.Duration(0); at < 1500*time.Millisecond; at += deskTick {
		s := deskSpeed(at)
		if s < last {
			t.Fatalf("slower at %v", at)
		}
		last = s
		total += s
	}
	if total < 800 || total > 1500 {
		t.Errorf("1.5 s crosses %d px", total)
	}
	// a device that stops working is noticed
	l.fail = true
	press(d, 46)
	if !d.failed.Load() {
		t.Error("a failed device wasn't noticed")
	}
}

func TestDeskInputClose(t *testing.T) {
	l := &deskLog{}
	var made []*fakeSink
	d, _ := newDeskInput(func(name string, keys, rels []int) (deskSink, error) {
		f := &fakeSink{name: name, log: l}
		made = append(made, f)
		return f, nil
	}, nil)
	d.set(deskType)
	d.key(42, 1)
	d.close()
	if got := l.take(); got != "k42:1 k42:0" || !made[0].closed || !made[1].closed {
		t.Errorf("closing must let go of keys first: %s", got)
	}
	d.key(30, 1) // afterwards nothing breaks
	d.close()
	var none *deskInput
	none.set(deskMouse)
	none.close()
	if none.now() != deskOff {
		t.Error("no devices")
	}
	// the second device can't be made: the first doesn't stay behind
	made = nil
	if _, err := newDeskInput(func(name string, keys, rels []int) (deskSink, error) {
		if len(rels) > 0 {
			return nil, errors.New("no")
		}
		f := &fakeSink{name: name, log: l}
		made = append(made, f)
		return f, nil
	}, nil); err == nil || !made[0].closed {
		t.Error("the keyboard stayed behind")
	}
}

// ---- the desktop itself ----

type fakeDesk struct {
	mu            sync.Mutex
	plugged, on   bool
	login, ready  bool
	startErr      error
	free          int
	starts, stops int
	cleaned       []string
	cleans        int
	units         []string
	inputErr      error
	modes         []string      // picture sizes set on the running desktop
	gate          chan struct{} // start waits for it, if set
}

func (f *fakeDesk) locked(fn func()) { f.mu.Lock(); defer f.mu.Unlock(); fn() }

func deskApp(t *testing.T) (*App, *Home, *fakeDesk) {
	t.Helper()
	a, h := touchApp(t, 6)
	f := &fakeDesk{plugged: true, ready: true, free: 200, units: []string{"gvfs-daemon.service"}}
	old, oldReady := deskHost, deskReady
	t.Cleanup(func() { deskHost, deskReady = old, oldReady })
	deskReady = func() bool { return f.ready }
	deskHost.available = func() bool { return true }
	deskHost.plugged = func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.plugged }
	deskHost.running = func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.on }
	deskHost.login = func() bool { return f.login }
	deskHost.memFree = func() int { return f.free }
	deskHost.setMode = func(m string) error { f.locked(func() { f.modes = append(f.modes, m) }); return nil }
	deskHost.usb = func() deskUSB { return deskUSB{host: true, mouse: true} }
	deskHost.start = func() error {
		if f.gate != nil {
			<-f.gate
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.starts++
		if f.startErr == nil {
			f.on = true
			f.units = append(f.units, "gvfs-mtp.service", "xdg-desktop-portal.service")
		}
		return f.startErr
	}
	deskHost.stop = func() error { f.locked(func() { f.stops++; f.on = false }); return nil }
	deskHost.leftovers = func() []string { f.mu.Lock(); defer f.mu.Unlock(); return append([]string(nil), f.units...) }
	deskHost.clean = func(u []string) { f.locked(func() { f.cleaned, f.cleans = u, f.cleans+1 }) }
	log := &deskLog{}
	deskHost.input = func(name string, keys, rels []int) (deskSink, error) {
		return &fakeSink{name: name, log: log}, f.inputErr
	}
	t.Cleanup(func() { a.desk.in.close() })
	return a, h, f
}

// pump runs what background jobs hand back, until ok.
func pump(t *testing.T, a *App, what string, ok func() bool) {
	t.Helper()
	end := time.After(5 * time.Second)
	for !ok() {
		select {
		case fn := <-a.work:
			fn()
		case <-end:
			t.Fatalf("timed out waiting for %s (top %T)", what, a.top())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func top[T View](a *App) bool { _, ok := a.top().(T); return ok }

func TestDesktopStartsAndStops(t *testing.T) {
	a, _, f := deskApp(t)
	a.status.Battery, a.status.Charging = 86, true
	now := time.Now()
	a.deskLook(now, true)
	if !top[*DeskAsk](a) {
		t.Fatalf("plugging in a display should ask: %T", a.top())
	}
	touchShot(t, a, "desk-ask")
	tapKey(a, 4)
	pump(t, a, "the controls", func() bool { return top[*DeskView](a) })
	if !a.desk.running || f.starts != 1 || a.busy() != "" || a.desk.in == nil {
		t.Fatalf("running %v, %d starts, busy %q", a.desk.running, f.starts, a.busy())
	}
	if b, _ := os.ReadFile(filepath.Join(filepath.Dir(configPath()), "desktop-mode")); string(b) != "1280x720\n" {
		t.Errorf("picture size %q", b)
	}
	a.desk.usb = deskUSB{host: true, mouse: true}
	a.deskMemory(now, 153)
	touchShot(t, a, "desk-view")

	// the mouse and keyboard from here
	tapKey(a, 4)
	if a.desk.in.now() != deskMouse {
		t.Error("4 should be the mouse")
	}
	touchShot(t, a, "desk-mouse")
	a.desk.in.set(deskType)
	touchShot(t, a, "desk-type")
	// something comes up in front (a low battery alert, say): the keys are Duo's again
	a.push(&Confirm{title: "X", msg: "Y"})
	a.deskKeysCheck(time.Now())
	if a.desk.in.now() != deskOff {
		t.Error("Duo needs its keys back for the alert")
	}
	a.pop()

	// HIDE leaves it running; opening Desktop comes back, without a second start
	tapKey(a, 8)
	if !top[*Home](a) || !a.desk.running {
		t.Fatalf("HIDE: %T, running %v", a.top(), a.desk.running)
	}
	a.startDesktop()
	a.startDesktop()
	if !top[*DeskView](a) || len(a.stack) != 2 || f.starts != 1 {
		t.Fatalf("%T, %d screens, %d starts", a.top(), len(a.stack), f.starts)
	}

	// CLOSE asks; NO keeps it
	tapKey(a, 7)
	touchShot(t, a, "desk-close")
	tapKey(a, 8)
	if f.stops != 0 || !a.desk.running {
		t.Fatal("NO closed it")
	}
	tapKey(a, 7)
	tapKey(a, 4)
	pump(t, a, "it to close", func() bool { return !a.desk.running && a.busy() == "" })
	if f.stops != 1 || !top[*Home](a) || a.desk.in != nil {
		t.Errorf("%d stops, %T", f.stops, a.top())
	}
	if len(f.modes) != 0 {
		t.Errorf("nothing was unplugged, but the size was set: %v", f.modes)
	}
	// only what came with the desktop is stopped, and that's done by the time it says closed
	if f.cleans != 1 {
		t.Errorf("%d clean-ups", f.cleans)
	}
	if got := strings.Join(f.cleaned, " "); got != "gvfs-mtp.service xdg-desktop-portal.service" {
		t.Errorf("stopped %q", got)
	}
}

// In the mouse mode 8 goes back to the controls. Pressing it again by mistake used to ask to
// close the desktop (the user: "so you want me to close desktop?"). However often it's pressed,
// 8 must never offer to close it.
func TestDesktop8NeverCloses(t *testing.T) {
	a, _, f := deskApp(t)
	a.startDesktop()
	pump(t, a, "the controls", func() bool { return top[*DeskView](a) })
	tapKey(a, 4)
	press(a.desk.in, 9) // 8, in the mouse mode
	if a.desk.in.now() != deskOff || !top[*DeskView](a) {
		t.Fatalf("8 should go back to the controls: mode %d, %T", a.desk.in.now(), a.top())
	}
	tapKey(a, 8)
	if !top[*Home](a) || !a.desk.running || f.stops != 0 {
		t.Fatalf("a second 8: %T, running %v, %d stops", a.top(), a.desk.running, f.stops)
	}
	if b := (&DeskView{}).Bar(a); b[3].Label != "CLOSE" || b[4].Label != "HIDE" {
		t.Errorf("the key bar says %q on 7 and %q on 8", b[3].Label, b[4].Label)
	}
}

// Asking: once per display, not for a TV that blinks while it wakes up, never in the way.
func TestDesktopAsks(t *testing.T) {
	a, _, f := deskApp(t)
	t0 := time.Now()
	a.push(newInput("X", "", "", 5, false, func(string) {}))
	a.deskLook(t0, true)
	a.deskLook(t0.Add(time.Second), true)
	if !top[*Input](a) {
		t.Fatalf("asked while typing: %T", a.top())
	}
	a.pop()
	a.push(&Lock{})
	a.deskLook(t0.Add(2*time.Second), true)
	if !top[*Lock](a) {
		t.Fatalf("asked over the lock screen: %T", a.top())
	}
	a.pop()
	a.deskLook(t0.Add(3*time.Second), true)
	if !top[*DeskAsk](a) {
		t.Fatalf("should ask now: %T", a.top())
	}
	tapKey(a, 8) // NO
	a.deskLook(t0.Add(4*time.Second), false)
	a.deskLook(t0.Add(6*time.Second), true) // the TV blinked
	if !top[*Home](a) || f.starts != 0 {
		t.Fatalf("asked again after a blink: %T", a.top())
	}
	a.deskLook(t0.Add(time.Minute), false)
	a.deskLook(t0.Add(2*time.Minute), true) // plugged in again
	if !top[*DeskAsk](a) {
		t.Fatalf("should ask about the next display: %T", a.top())
	}
	a.deskLook(t0.Add(121*time.Second), false) // and out again: the question goes
	a.animating()
	if !top[*Home](a) {
		t.Errorf("the question stayed: %T", a.top())
	}
	a.cfg.DeskAsk = false
	a.deskLook(t0.Add(5*time.Minute), true)
	if !top[*Home](a) {
		t.Error("asked though it's turned off")
	}
}

func TestDesktopUnplugged(t *testing.T) {
	a, _, f := deskApp(t)
	t0 := time.Now()
	a.deskLook(t0, true)
	tapKey(a, 4)
	pump(t, a, "the controls", func() bool { return top[*DeskView](a) })
	a.deskLook(t0.Add(time.Second), false)
	touchShot(t, a, "desk-unplugged")
	a.deskLook(t0.Add(10*time.Second), false)
	if !top[*DeskView](a) || !a.desk.running {
		t.Fatalf("too soon: %T", a.top())
	}
	a.desk.in.set(deskType) // typing: not now
	a.deskLook(t0.Add(40*time.Second), false)
	if !top[*DeskView](a) {
		t.Fatalf("asked while the keys were the desktop's: %T", a.top())
	}
	a.deskFree()
	a.deskLook(t0.Add(41*time.Second), false)
	if !top[*Confirm](a) {
		t.Fatalf("should ask: %T", a.top())
	}
	touchShot(t, a, "desk-unplugged-ask")
	tapKey(a, 8) // keep it
	a.deskLook(t0.Add(10*time.Minute), false)
	if !top[*DeskView](a) || f.stops != 0 || !a.desk.running {
		t.Fatalf("it must never close by itself, or ask twice: %T, %d stops", a.top(), f.stops)
	}
	a.deskLook(t0.Add(11*time.Minute), true) // back in: carries on, no question
	if !top[*DeskView](a) || a.desk.pending {
		t.Errorf("plugged back in: %T", a.top())
	}
	// and at the chosen size: on the device the TV had gone from 720p to its own 1080p
	waitFor(t, "the picture size", 3*time.Second, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.modes) > 0 })
	a.deskLook(t0.Add(12*time.Minute), true) // still plugged in: not again
	time.Sleep(30 * time.Millisecond)
	f.locked(func() {
		if strings.Join(f.modes, " ") != "1280x720" {
			t.Errorf("sizes set: %v, want 1280x720 once", f.modes)
		}
	})
}

// The controls never open over the lock screen: that would go round the PIN.
func TestDesktopLock(t *testing.T) {
	a, _, f := deskApp(t)
	f.gate = make(chan struct{})
	a.cfg.PIN = "1234"
	a.startDesktop()
	a.lock() // locked while it starts
	close(f.gate)
	pump(t, a, "the start", func() bool { return a.desk.running })
	if !top[*Lock](a) || len(a.stack) != 2 {
		t.Fatalf("over the lock screen: %T, %d screens", a.top(), len(a.stack))
	}
	a.showDesk()
	if !top[*Lock](a) {
		t.Fatalf("showDesk: %T", a.top())
	}
	a.pop()
	a.showDesk()
	a.lock()
	f.locked(func() { f.on = false })
	a.deskEnded(false) // it closes while locked
	if !top[*Lock](a) || len(a.stack) != 2 {
		t.Fatalf("the lock screen must stay, the controls go: %T, %d screens", a.top(), len(a.stack))
	}
	// the clean-up has to be over before another one can start, or it would take its settings
	if !a.desk.busy {
		t.Error("another desktop could start during the clean-up")
	}
	pump(t, a, "the clean-up", func() bool { return !a.desk.busy })
	if f.locked(func() {}); f.cleans != 1 {
		t.Errorf("%d clean-ups", f.cleans)
	}
}

func TestDesktopRefusals(t *testing.T) {
	a, _, f := deskApp(t)
	check := func(what, title string) {
		t.Helper()
		c, ok := a.top().(*Confirm)
		if !ok || c.title != title || f.starts != 0 {
			t.Fatalf("%s: %T %+v, %d starts", what, a.top(), c, f.starts)
		}
		touchShot(t, a, "desk-"+strings.ReplaceAll(what, " ", "-"))
		a.pop()
	}
	f.plugged = false
	a.startDesktop()
	check("no screen", "NO SCREEN FOUND")
	f.plugged, f.login = true, true
	a.startDesktop()
	check("lightdm", "DESKTOP")
	f.login, f.free = false, 90
	a.startDesktop()
	check("low memory", "LOW ON MEMORY")
	f.ready = false
	a.startDesktop()
	d, ok := a.top().(*DocText)
	if !ok || d.title != "SET UP DESKTOP MODE" || !d.keyOnly || f.starts != 0 {
		t.Fatalf("not set up: %T", a.top())
	}
	touchShot(t, a, "desk-setup")
	a.pop()

	// it can't start: says why, cleans up, and can be tried again
	f.ready, f.free, f.startErr = true, 200, errors.New("The desktop closed right after starting")
	a.startDesktop()
	pump(t, a, "the failure", func() bool { return top[*Confirm](a) })
	if a.desk.running || a.desk.busy || a.busy() != "" {
		t.Errorf("after a failure: %+v", a.desk)
	}
	touchShot(t, a, "desk-failed")
	a.pop()
	f.startErr = nil
	// no uinput: the desktop runs, and Duo says the keys can't control it
	f.inputErr = errors.New("permission denied")
	a.startDesktop()
	pump(t, a, "the controls", func() bool { return top[*DeskView](a) })
	tapKey(a, 4)
	if c, ok := a.top().(*Confirm); !ok || !strings.Contains(c.msg, "permission denied") {
		t.Errorf("no virtual keyboard: %T", a.top())
	}
}

// Esc during the start only hides the wait: Duo still has to know that the desktop runs.
func TestDesktopStartCancelled(t *testing.T) {
	a, _, f := deskApp(t)
	f.gate = make(chan struct{})
	a.startDesktop()
	a.dispatch(cp0.Key{Code: 1, Name: "ESC"})
	if a.busy() != "" {
		t.Fatal("Esc should hide the wait")
	}
	a.startDesktop() // not twice
	close(f.gate)
	pump(t, a, "the desktop", func() bool { return a.desk.running && !a.desk.busy })
	time.Sleep(50 * time.Millisecond)
	if f.starts != 1 {
		t.Errorf("%d starts", f.starts)
	}
}

func TestDesktopMemoryWarning(t *testing.T) {
	a, _, _ := deskApp(t)
	a.desk.running = true
	t0 := time.Now()
	warned := func() bool { w := a.toast != ""; a.toast = ""; return w }
	a.deskMemory(t0, 100)
	a.deskMemory(t0, -1)
	if warned() {
		t.Error("warned with memory to spare")
	}
	a.deskMemory(t0, 30)
	if !warned() {
		t.Error("should warn")
	}
	a.deskMemory(t0.Add(5*time.Minute), 31)
	a.deskMemory(t0.Add(6*time.Minute), 60) // hovering: not again
	a.deskMemory(t0.Add(7*time.Minute), 40)
	if warned() {
		t.Error("warned again without recovering")
	}
	a.deskMemory(t0.Add(8*time.Minute), 120)
	a.deskMemory(t0.Add(9*time.Minute), 30)
	if !warned() {
		t.Error("should warn the next time")
	}
	a.desk.since = t0.Add(-75 * time.Minute)
	a.desk.plugged = true
	a.push(&DeskView{})
	touchShot(t, a, "desk-low")
	a.pop()
	a.push(desktopPage(a))
	touchShot(t, a, "desk-settings")
}

func TestDeskUSB(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "inputs")
	builtin := "I: Bus=0018\nN: Name=\"tca8418c\"\nP: Phys=i2c\nH: Handlers=sysrq kbd event3 \n"
	os.WriteFile(in, []byte(builtin), 0o644)
	os.MkdirAll(filepath.Join(dir, "usb", "usb1"), 0o755)
	os.MkdirAll(filepath.Join(dir, "usb", "1-0:1.0"), 0o755) // the Cardputer's own root hub
	if u := readDeskUSB(filepath.Join(dir, "usb"), in); u != (deskUSB{}) {
		t.Errorf("switch on the left: %+v", u)
	}
	os.MkdirAll(filepath.Join(dir, "usb", "1-1"), 0o755)
	if u := readDeskUSB(filepath.Join(dir, "usb"), in); u != (deskUSB{host: true}) {
		t.Errorf("switch on the right: %+v", u)
	}
	// a real wireless mouse says it's a keyboard too
	mouse := "\nN: Name=\"Wireless Mouse\"\nP: Phys=usb-3f980000.usb-1.2/input1:1\nH: Handlers=sysrq kbd leds mouse0 event5 \n"
	os.WriteFile(in, []byte(builtin+mouse), 0o644)
	if u := readDeskUSB(filepath.Join(dir, "usb"), in); u != (deskUSB{host: true, mouse: true}) {
		t.Errorf("a mouse: %+v", u)
	}
	os.WriteFile(in, []byte(builtin+mouse+"\nN: Name=\"Keys\"\nP: Phys=usb-3f980000.usb-1.3/input0\nH: Handlers=sysrq kbd event6 \n"), 0o644)
	if u := readDeskUSB(filepath.Join(dir, "usb"), in); u != (deskUSB{host: true, mouse: true, keyboard: true}) {
		t.Errorf("both: %+v", u)
	}
}

// ---- what gets installed ----

// The permission is as small as it can be, and nothing starts at boot or uses lightdm.
func TestDesktopFiles(t *testing.T) {
	rule := deviceFile("49-duo-desktop.rules")
	code := rule[strings.Index(rule, "polkit.addRule"):]
	for _, want := range []string{"subject.user == 'pi'", "action.id == 'org.freedesktop.systemd1.manage-units'",
		"action.lookup('unit') == 'duo-desktop.service'", "action.lookup('verb') == 'start'", "action.lookup('verb') == 'stop'"} {
		if strings.Count(code, want) != 1 {
			t.Errorf("the rule should have %q once", want)
		}
	}
	if strings.Count(code, "||") != 1 || strings.Count(code, "&&") != 3 || strings.Count(code, "Result.YES") != 1 {
		t.Errorf("the rule got wider: %s", code)
	}
	unit := desktopUnitFile("sam")
	for _, want := range []string{"\nUser=sam\n", "PAMName=login", "TTYPath=/dev/tty7", "OOMScoreAdjust=800", "Restart=no",
		shortSum(rule), "ExecStart=" + deskScript + " session", "ExecCondition=+" + deskScript + " check"} {
		if !strings.Contains(unit, want) {
			t.Errorf("the service lacks %q", want)
		}
	}
	if strings.Contains(unit, "[Install]") || strings.Contains(unit, "@RULE@") || strings.Contains(unit, "User=pi") {
		t.Error("the service must never start at boot, and needs its user and checksum")
	}
	for _, l := range strings.Split(unit, "\n") { // as root: only Duo's own script
		if strings.Contains(l, "=+") && !strings.Contains(l, "=+"+deskScript+" ") {
			t.Errorf("runs something else as root: %s", l)
		}
	}
	script := deviceFile("duo-desktop")
	if strings.Contains(script, "start lightdm") || strings.Contains(script, "card0") || strings.Contains(script, "\r") {
		t.Error("the script must not start lightdm or count on card0")
	}
	for _, m := range deskModes {
		if !strings.Contains(script, m) {
			t.Errorf("the script doesn't know %s", m)
		}
	}
	root := doctorRootScript()
	// the service goes in last: it stands for the rule, which can't be read back
	r, s, u := strings.Index(root, "mv -f "+deskRule), strings.Index(root, "mv -f "+deskScript), strings.Index(root, "mv -f "+deskUnit)
	if r < 0 || s < r || u < s {
		t.Errorf("order: rule %d, script %d, service %d", r, s, u)
	}
	if strings.Contains(root, "bak "+deskUnit) || !strings.Contains(root, "rm -f "+deskUnit+" "+deskScript+" "+deskRule) ||
		strings.Contains(root, "enable duo-desktop") {
		t.Error("undo should remove the files, and nothing should be enabled")
	}
}

func sh(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh here")
	}
	return p
}

// The panel's settings lose the update checker and nothing else, wherever it stands.
func TestDesktopPanelSed(t *testing.T) {
	shell := sh(t)
	m := regexp.MustCompile(`sed -E '([^']+)' "\$panel"`).FindStringSubmatch(deviceFile("duo-desktop"))
	if m == nil {
		t.Fatal("no sed in the script")
	}
	for in, want := range map[string]string{
		"widgets_right=tray power ejecter updater spacing2 connect spacing2 clock": "widgets_right=tray power ejecter connect spacing2 clock",
		"widgets_right=updater spacing2 clock":                                     "widgets_right=clock",
		"widgets_right=clock updater":                                              "widgets_right=clock ",
		"widgets_left=smenu spacing4 launchers":                                    "widgets_left=smenu spacing4 launchers",
		"widgets_right=myupdater updaters":                                         "widgets_right=myupdater updaters",
		"updater_interval=24":                                                      "updater_interval=24",
	} {
		cmd := exec.Command(shell, "-c", "sed -E '"+m[1]+"'")
		cmd.Stdin = strings.NewReader(in + "\n")
		out, err := cmd.Output()
		if got := strings.TrimRight(string(out), "\r\n"); err != nil || got != want {
			t.Errorf("%q: %q, want %q (%v)", in, got, want, err)
		}
	}
	for _, f := range []string{deviceFile("duo-desktop"), doctorRootScript()} {
		cmd := exec.Command(shell, "-n")
		cmd.Stdin = strings.NewReader(f)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("sh -n: %s", out)
		}
	}
}

// Installing and undoing for real, as a user in a folder of its own: the root script with its
// paths moved there and systemctl, chown left out.
func TestDesktopInstallScript(t *testing.T) {
	shell := sh(t)
	if os.PathSeparator != '/' {
		t.Skip("runs on the Cardputer")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	os.MkdirAll(bin, 0o755)
	for _, n := range []string{"systemctl", "chown"} {
		os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\necho "+n+" \"$@\" >> "+dir+"/calls\n"), 0o755)
	}
	s := doctorRootScript()
	for _, p := range []string{"/etc/systemd/system", "/etc/polkit-1", "/usr/local/lib"} {
		s = strings.ReplaceAll(s, p, dir+p)
	}
	os.MkdirAll(dir+"/etc/systemd/system", 0o755)
	runIt := func(arg string) string {
		cmd := exec.Command(shell, "-c", s, "doctor", arg)
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	for _, bad := range []string{"desktop:", "desktop:a b", "desktop:x';y", "desktop:$(id)", "desktop:-x"} {
		if out := runIt(bad); !strings.Contains(out, "fail desktop") || exists(dir+deskUnit) {
			t.Fatalf("%s: %s", bad, out)
		}
	}
	for i := 0; i < 2; i++ { // again is fine: an update
		if out := runIt("desktop:sam"); !strings.Contains(out, "ok desktop") {
			t.Fatal(out)
		}
	}
	unit, _ := os.ReadFile(dir + deskUnit)
	if want := strings.ReplaceAll(desktopUnitFile("sam"), "/usr/local/lib", dir+"/usr/local/lib"); string(unit) != want {
		t.Errorf("the installed service differs from what Duo checks for:\n%s", unit)
	}
	rule, _ := os.ReadFile(dir + deskRule)
	if !strings.Contains(string(rule), "subject.user == 'sam'") || strings.Contains(string(rule), "'pi'") {
		t.Errorf("rule: %s", rule)
	}
	if fi, err := os.Stat(dir + deskScript); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("script: %v %v", fi, err)
	}
	if out := runIt("undo-desktop"); !strings.Contains(out, "ok undo-desktop") || exists(dir+deskUnit) || exists(dir+deskScript) || exists(dir+deskRule) {
		t.Errorf("undo: %s", out)
	}
	left, _ := filepath.Glob(dir + "/*/*/*/*duo*")
	more, _ := filepath.Glob(dir + "/*/*/*duo*")
	if n := len(left) + len(more); n != 0 {
		t.Errorf("left behind: %v %v", left, more)
	}
	if calls, _ := os.ReadFile(dir + "/calls"); strings.Contains(string(calls), "enable") || !strings.Contains(string(calls), "stop duo-desktop.service") {
		t.Errorf("calls: %s", calls)
	}
}
