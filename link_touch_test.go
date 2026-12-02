package main

import (
	"dslauncher/cp0"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func touchApp(t *testing.T, n int) (*App, *Home) {
	t.Helper()
	conf := filepath.Join(t.TempDir(), "config")
	t.Setenv("DSL_CONFIG", conf) // never the real settings
	a := testApp(t)
	a.cfg.path = conf
	a.apps = nil
	for i := 0; i < n; i++ {
		a.apps = append(a.apps, &Entry{Key: fmt.Sprintf("app%02d", i), Name: fmt.Sprintf("App %d", i), Comment: "An app"})
	}
	h := newHome(a)
	a.stack = []View{h}
	a.dimLevel = 0
	return a, h
}

// touchShot draws the screen (DSL_DOC_SHOTS=<dir> saves it).
func touchShot(t *testing.T, a *App, name string) {
	t.Helper()
	a.toastTill = time.Time{}
	for i := 0; i < 20; i++ { // let the home screen settle
		if h, ok := a.stack[0].(*Home); ok {
			h.last = time.Now().Add(-33 * time.Millisecond)
		}
		a.draw()
	}
	a.saveShot(name)
}

// tapKey presses one of keys 4-8.
func tapKey(a *App, n int) { a.dispatch(cp0.Key{Code: n + 1, Ch: rune('0' + n)}) }

// swipe drags a finger from (x0, y0) to (x1, y1) in steps over d and lifts it.
func swipe(a *App, x0, y0, x1, y1 float64, steps int, d time.Duration) {
	at := time.Now()
	a.handleTouch(touchEvent{touchDown, x0, y0, at})
	for i := 1; i <= steps; i++ {
		f := float64(i) / float64(steps)
		at = at.Add(d / time.Duration(steps))
		a.handleTouch(touchEvent{touchMove, x0 + (x1-x0)*f, y0 + (y1-y0)*f, at})
	}
	a.handleTouch(touchEvent{touchUp, x1, y1, at.Add(5 * time.Millisecond)})
}

func tap(a *App, x, y float64) {
	at := time.Now()
	a.handleTouch(touchEvent{touchDown, x, y, at})
	a.handleTouch(touchEvent{touchUp, x + 1, y, at.Add(60 * time.Millisecond)})
}

// Swiping to the left used to send LEFT, so the strip went to the right.
func TestSwipeFollowsFinger(t *testing.T) {
	a, h := touchApp(t, 20)
	h.sel = 10
	swipe(a, 250, 90, 250-stripStep, 90, 8, 600*time.Millisecond) // slow: one app's width
	if h.sel != 11 {
		t.Errorf("a swipe to the left chose app %d, want 11 (the next one)", h.sel)
	}
	h.slide = 0
	swipe(a, 200, 90, 200+2*stripStep, 90, 16, 900*time.Millisecond)
	if h.sel != 9 {
		t.Errorf("a swipe of two apps to the right chose %d, want 9", h.sel)
	}

	// while the finger is down the strip is exactly under it, with no jump when the choice moves on
	h.sel, h.slide = 10, 0
	at := time.Now()
	a.handleTouch(touchEvent{touchDown, 250, 90, at})
	for x := 250.0; x > 160; x -= 3 {
		at = at.Add(16 * time.Millisecond)
		a.handleTouch(touchEvent{touchMove, x, 90, at})
		h.Draw(a)
		if got, want := 10*stripStep-(float64(h.sel)*stripStep-h.slide*stripStep), x-250; h.drag && math.Abs(got-want) > 0.01 {
			t.Fatalf("finger moved %.0f px, the strip %.2f", want, got)
		}
	}
	if !h.drag || h.Animating(a) && math.Abs(h.slide) < 0.02 {
		t.Error("the strip should be held")
	}
	// the stereo goes away with the finger down: the strip is let go and settles
	a.handleTouch(touchEvent{touchCancel, 0, 0, at})
	if h.drag {
		t.Error("cancel should let go")
	}
	for i := 0; i < 60; i++ {
		h.last = time.Now().Add(-33 * time.Millisecond)
		h.Draw(a)
	}
	if h.slide != 0 {
		t.Errorf("the strip did not settle: %.3f", h.slide)
	}
}

func TestFlick(t *testing.T) {
	a, h := touchApp(t, 20)
	h.sel = 10
	swipe(a, 260, 90, 232, 90, 3, 45*time.Millisecond) // 28 px in 45 ms
	if h.sel < 12 || h.sel > 15 {
		t.Errorf("a flick chose %d, want it to glide 2 to 5 apps on", h.sel)
	}
	h.sel, h.slide = 10, 0
	swipe(a, 250, 90, 242, 90, 2, 32*time.Millisecond) // short but quick
	if h.sel != 11 {
		t.Errorf("a short flick chose %d, want 11", h.sel)
	}
	h.sel, h.slide = 10, 0
	swipe(a, 250, 90, 240, 90, 10, 900*time.Millisecond) // a nudge goes back
	if h.sel != 10 {
		t.Errorf("a slow nudge chose %d, want 10", h.sel)
	}
	// wraps; one or no apps are fine
	h.sel, h.slide = 19, 0
	swipe(a, 250, 90, 250-stripStep, 90, 8, 600*time.Millisecond)
	if h.sel != 0 {
		t.Errorf("past the end chose %d, want 0", h.sel)
	}
	for n := 0; n < 4; n++ {
		a, h := touchApp(t, n)
		swipe(a, 300, 90, 140, 90, 5, 60*time.Millisecond)
		h.Draw(a)
		if n > 0 && (h.sel < 0 || h.sel >= n) {
			t.Errorf("%d apps: chose %d", n, h.sel)
		}
	}
}

func TestHomeTaps(t *testing.T) {
	a, h := touchApp(t, 20)
	h.sel = 10
	mid := float64(paneRX + paneRW/2)
	tap(a, mid+stripStep, 95) // the next tile
	if h.sel != 11 || len(a.stack) != 1 {
		t.Errorf("tap on the next app chose %d", h.sel)
	}
	tap(a, 60, 60)
	if !h.calendar {
		t.Error("a tap on the clock should show the calendar")
	}
	a.apps[11].Builtin = "calc" // the chosen app: a tap opens it
	h.slide = 0
	a.sim = true
	tap(a, mid, 95)
	if _, ok := a.top().(*Calc); !ok {
		t.Errorf("tap on the chosen app opened %T", a.top())
	}
}

func TestTouchLists(t *testing.T) {
	a, _ := touchApp(t, 3)
	hits := 0
	l := page("TEST", artInfo)
	for i := 0; i < 20; i++ {
		l.Rows = append(l.Rows, &Row{Label: fmt.Sprint(i), Kind: rowAction, Do: func(a *App, r *Row) { hits++ }})
	}
	l.Rows[4] = &Row{Label: "slider", Kind: rowSlider, Num: 50, Max: 100, Step: 10}
	a.push(l)
	l.Sel = 2
	swipe(a, 100, 100, 100, 100-17*3, 12, 400*time.Millisecond) // up: the list goes up
	if l.Sel != 5 {
		t.Errorf("dragging up three rows chose %d, want 5", l.Sel)
	}
	swipe(a, 100, 40, 100, 40+17*2, 12, 400*time.Millisecond)
	if l.Sel != 3 {
		t.Errorf("dragging down two rows chose %d, want 3", l.Sel)
	}
	l.Draw(a)
	if l.top != 0 {
		t.Fatalf("top %d", l.top)
	}
	tap(a, 100, float64(barH+3+17+5)) // row 1
	if l.Sel != 1 || hits != 1 {
		t.Errorf("tap: chose %d, %d hits", l.Sel, hits)
	}
	y := float64(barH + 3 + 17*4 + 5)
	tap(a, 290, y) // the slider: chosen, not changed
	if l.Sel != 4 || l.Rows[4].Num != 50 {
		t.Errorf("first tap on a slider: chose %d, value %d", l.Sel, l.Rows[4].Num)
	}
	tap(a, 260, y)
	tap(a, 260, y)
	if l.Rows[4].Num != 70 {
		t.Errorf("taps right of the knob: %d, want 70", l.Rows[4].Num)
	}
	tap(a, 180, y)
	if l.Rows[4].Num != 60 {
		t.Errorf("a tap left of the knob: %d, want 60", l.Rows[4].Num)
	}

	// another screen comes up under the finger: the rest of the swipe doesn't reach it
	at := time.Now()
	a.handleTouch(touchEvent{touchDown, 100, 100, at})
	l2 := page("OVER", artInfo, &Row{Label: "a"}, &Row{Label: "b"}, &Row{Label: "c"})
	a.push(l2)
	a.handleTouch(touchEvent{touchMove, 100, 40, at.Add(20 * time.Millisecond)})
	a.handleTouch(touchEvent{touchUp, 100, 40, at.Add(40 * time.Millisecond)})
	if l2.Sel != 0 || l.Sel != 4 {
		t.Errorf("a swipe leaked: %d %d", l2.Sel, l.Sel)
	}
}

// A tap must never act behind the lock screen, and a double tap never presses Enter in text.
func TestTouchLockAndText(t *testing.T) {
	a, h := touchApp(t, 5)
	a.cfg.PIN = "1234"
	a.push(&Lock{})
	sel := h.sel
	swipe(a, 250, 90, 180, 90, 5, 100*time.Millisecond)
	if _, ok := a.top().(*Lock); !ok || h.sel != sel {
		t.Fatalf("a sideways swipe on the lock screen did something: %T", a.top())
	}
	swipe(a, 200, 120, 200, 60, 5, 100*time.Millisecond)
	if _, ok := a.top().(*Input); !ok {
		t.Fatalf("swiping up should ask for the PIN, got %T", a.top())
	}
	tap(a, 200, 60)
	tap(a, 200, 60)
	if _, ok := a.top().(*Input); !ok || a.lockIndex() < 0 {
		t.Fatalf("a double tap on the PIN box pressed Enter: %T", a.top())
	}
}

func TestTouchQueueMergesMoves(t *testing.T) {
	var q touchQueue
	q.add(touchEvent{act: touchDown, x: 1})
	for i := 0; i < 500; i++ {
		q.add(touchEvent{act: touchMove, x: float64(i)})
	}
	q.add(touchEvent{act: touchUp, x: 499})
	if ev := q.take(); len(ev) != 3 || ev[1].x != 499 || ev[2].act != touchUp {
		t.Fatalf("%d events: %+v", len(ev), ev)
	}
}

// Over the connection: WELCOME offers touch, positions are kept on the screen, bad ones are
// ignored, and a finger still down when the stereo leaves is cancelled.
func TestTouchProtocol(t *testing.T) {
	s, f := newTestLink(t)
	var log []string
	s.h.touch = func(act, x, y int) {
		f.mu.Lock()
		log = append(log, fmt.Sprintf("%d:%d,%d", act, x, y))
		f.mu.Unlock()
	}
	s.store.Stereos = append(s.store.Stereos, linkStereo{Name: "Radio", Hash: tokenHash("tok")})
	c := dialLink(t, s, "Radio", "tok")
	typ, m := c.next()
	if typ != lkWelcome || m["touch"] != true {
		t.Fatalf("WELCOME %#x %v", typ, m)
	}
	send := func(act byte, x, y uint16) {
		p := []byte{act, 0, 0, 0, 0}
		binary.BigEndian.PutUint16(p[1:], x)
		binary.BigEndian.PutUint16(p[3:], y)
		c.send(lkTouch, p)
	}
	send(touchDown, 10, 20)
	send(touchMove, 5000, 5000)
	send(9, 1, 1)
	c.send(lkTouch, []byte{1, 2})
	time.Sleep(150 * time.Millisecond)
	c.c.Close()
	waitFor(t, "the stereo to leave", 3*time.Second, func() bool { return s.connected() == "" })
	waitFor(t, "the cancel", 3*time.Second, func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(log) >= 3 })
	f.mu.Lock()
	defer f.mu.Unlock()
	if got, want := strings.Join(log, " "), fmt.Sprintf("0:10,20 1:%d,%d 3:0,0", W-1, H-1); got != want {
		t.Errorf("touches %q, want %q", got, want)
	}
}

// ---- the car ----

func TestCarWatch(t *testing.T) {
	var w carWatch
	t0 := time.Now()
	if w.saw(t0, false) {
		t.Error("asked with nothing in range")
	}
	if !w.saw(t0, true) {
		t.Error("should ask on arriving")
	}
	w.asked = true
	for m := 1; m < 30; m++ { // in the car for half an hour; some looks miss the network
		if w.saw(t0.Add(time.Duration(m)*time.Minute), m%3 != 0) {
			t.Fatalf("asked again after %d minutes", m)
		}
	}
	if !w.saw(t0.Add(45*time.Minute), true) {
		t.Error("should ask on the next arrival")
	}

	in, use := parseCarScan(" :Home\n*:My\\:Car\r\n ::\n :\n :Cafe = 1\n")
	if !in["My:Car"] || use != "My:Car" || !in["Home"] || !in["Cafe = 1"] || len(in) != 3 {
		t.Errorf("scan %v, in use %q", in, use)
	}
}

func TestLinkGoneTiming(t *testing.T) {
	t0 := time.Now()
	var g linkGone
	if g.left(t0, "") || g.left(t0.Add(time.Hour), "") {
		t.Error("asked though no stereo ever came")
	}
	g.left(t0, "Radio")
	if g.left(t0.Add(time.Minute), "") || g.left(t0.Add(time.Minute+goneAsk-time.Second), "") {
		t.Error("asked too soon after the stereo left")
	}
	if g.left(t0.Add(2*time.Minute), "Radio") { // it came back (a tunnel, say)
		t.Error("asked while it's back")
	}
	g.left(t0.Add(3*time.Minute), "")
	if !g.left(t0.Add(3*time.Minute+goneAsk), "") {
		t.Error("should ask once the stereo is gone a while")
	}
	g.asked = true
	if g.left(t0.Add(time.Hour), "") {
		t.Error("asked twice")
	}
}

// Turning Duo Link on never leaves the Wi-Fi the Cardputer is on without asking: the switch, L,
// and Set up a new stereo all ask, NO changes nothing, and it stays on until it's turned off.
func TestLinkAsksBeforeLeaving(t *testing.T) {
	a, h := carApp(t)
	on := "MyHome"
	was := linkWifiNow
	linkWifiNow = func(*App) string { return on }
	t.Cleanup(func() { linkWifiNow = was })

	a.push(linkPage(a))
	l := a.top().(*RowList)
	touchShot(t, a, "link-page")
	l.Sel = 0
	l.Key(a, cp0.Key{Name: "ENTER"}) // the switch
	c, ok := a.top().(*Confirm)
	if !ok || !strings.Contains(c.msg, "MyHome") || a.cfg.LinkOn || a.link.isRunning() {
		t.Fatalf("the switch should ask first: %T on %v", a.top(), a.cfg.LinkOn)
	}
	touchShot(t, a, "link-leave")
	tapKey(a, 8) // NO
	if a.top() != View(l) || a.cfg.LinkOn || a.link.isRunning() || l.Rows[0].On {
		t.Fatalf("NO turned something on: %T, on %v", a.top(), a.cfg.LinkOn)
	}
	l.Key(a, cp0.Key{Name: "ENTER"})
	tapKey(a, 4) // YES
	v, ok := a.top().(*LinkGo)
	if !ok || !a.cfg.LinkOn || !a.link.isRunning() {
		t.Fatalf("YES: %T, on %v", a.top(), a.cfg.LinkOn)
	}
	touchShot(t, a, "link-go")
	tapKey(a, 8) // hides it; Duo Link stays on
	if a.top() != View(l) || !a.cfg.LinkOn || !l.Rows[0].On {
		t.Fatalf("8 should only hide it: %T, on %v", a.top(), a.cfg.LinkOn)
	}
	touchShot(t, a, "link-page-on")

	// L while it's on: no question (nothing to leave), the steps again, and TURN OFF on 7
	a.pop()
	a.linkWifiUp = true
	h.Key(a, cp0.Key{Ch: 'l'})
	v, ok = a.top().(*LinkGo)
	if !ok {
		t.Fatalf("L while on: %T", a.top())
	}
	touchShot(t, a, "link-go-wait")
	tapKey(a, 7)
	if a.cfg.LinkOn || a.link.isRunning() || a.linkWifiUp {
		t.Fatal("TURN OFF left Duo Link on")
	}
	if !strings.Contains(a.toast, "usual Wi-Fi") {
		t.Errorf("toast %q", a.toast)
	}

	// L while off asks too; a failure turns it off again and says so
	h.Key(a, cp0.Key{Ch: 'l'})
	if _, ok := a.top().(*Confirm); !ok {
		t.Fatalf("L should ask first: %T", a.top())
	}
	tapKey(a, 4)
	v = a.top().(*LinkGo)
	v.fail(a, "The Cardputer couldn't make its Wi-Fi.")
	if a.cfg.LinkOn || a.link.isRunning() || !strings.HasSuffix(v.err, "Duo Link is off.") {
		t.Fatalf("a failure left it on: %v %q", a.cfg.LinkOn, v.err)
	}
	touchShot(t, a, "link-go-error")
	tapKey(a, 4)

	// not on any Wi-Fi: nothing to leave, so no question
	on = ""
	a.linkGo()
	if _, ok := a.top().(*LinkGo); !ok || !a.cfg.LinkOn {
		t.Fatalf("with no Wi-Fi to leave: %T", a.top())
	}
	a.pop()
	a.linkOff(false)

	// shared Wi-Fi with the stereo's own: leaving for it asks, and names both
	on, a.cfg.LinkWifi = "MyHome", false
	a.linkGo()
	c, ok = a.top().(*Confirm)
	if !ok || !strings.Contains(c.msg, "MyHome") || !strings.Contains(c.msg, "CarStereo_5F2A") {
		t.Fatalf("joining the car's Wi-Fi should ask: %T", a.top())
	}
	tapKey(a, 8)

	// Set up a new stereo uses the Cardputer's own Wi-Fi: it asks, and NO leaves the choice alone
	startLinkSetup(a)
	if _, ok := a.top().(*Confirm); !ok {
		t.Fatalf("set up should ask: %T", a.top())
	}
	tapKey(a, 8)
	if a.cfg.LinkWifi || a.cfg.LinkOn {
		t.Error("NO to set up changed the settings")
	}

	// the other pages
	a.push(linkCarPage(a))
	touchShot(t, a, "link-car-page")
	a.pop()
	a.push(linkMorePage(a))
	touchShot(t, a, "link-more-page")
	a.pop()
}

// When the stereo has gone a while Duo asks whether to turn Duo Link off: never over the lock
// screen or with the screen off, gone if the stereo comes back, and YES turns it off.
func TestLinkGoneAsks(t *testing.T) {
	a, _ := carApp(t)
	a.cfg.LinkOn = true
	if err := a.link.start(); err != nil {
		t.Fatal(err)
	}
	a.linkWifiUp = true
	long := func() { a.gone = linkGone{name: "Radio", since: time.Now().Add(-goneAsk - time.Second)} }
	long()
	a.push(&Lock{})
	a.checkGone()
	if _, ok := a.top().(*Lock); !ok {
		t.Fatalf("asked over the lock screen: %T", a.top())
	}
	a.pop()
	a.dimLevel = 2
	a.checkGone()
	a.dimLevel = 0
	if _, ok := a.top().(*Home); !ok {
		t.Fatalf("asked with the screen off: %T", a.top())
	}
	a.checkGone()
	if _, ok := a.top().(*LinkGoneAsk); !ok {
		t.Fatalf("should ask now: %T", a.top())
	}
	touchShot(t, a, "link-gone")
	tapKey(a, 8) // KEEP ON
	a.checkGone()
	if _, ok := a.top().(*Home); !ok || !a.cfg.LinkOn {
		t.Fatalf("KEEP ON: %T, on %v (or asked twice)", a.top(), a.cfg.LinkOn)
	}
	long()
	a.checkGone()
	tapKey(a, 4) // TURN OFF
	if a.cfg.LinkOn || a.link.isRunning() {
		t.Error("TURN OFF left Duo Link on")
	}
	a.checkGone()
	if _, ok := a.top().(*Home); !ok {
		t.Fatalf("asked with Duo Link off: %T", a.top())
	}
}

func carApp(t *testing.T) (*App, *Home) {
	a, h := touchApp(t, 8)
	a.sim = true
	a.link = newLinkServer(linkHooks{name: func() string { return "zero" }, capture: func([]uint16) error { return nil },
		key: func(int, bool) {}, changed: func() {}})
	a.link.addr, a.link.announce = "127.0.0.1:0", false
	t.Cleanup(a.link.shutdown)
	a.cfg.LinkCar, a.cfg.LinkFind, a.cfg.LinkWifi = "CarStereo_5F2A", true, true
	return a, h
}

func TestCarAsks(t *testing.T) {
	a, _ := carApp(t)
	a.carLooked(true, false)
	a.push(&Lock{})
	a.checkCar()
	if _, ok := a.top().(*Lock); !ok {
		t.Fatalf("asked over the lock screen: %T", a.top())
	}
	a.pop()
	a.push(newInput("X", "", "", 5, false, func(string) {}))
	a.checkCar()
	if _, ok := a.top().(*Input); !ok {
		t.Fatalf("asked while typing: %T", a.top())
	}
	a.pop()
	a.checkCar()
	if _, ok := a.top().(*CarAsk); !ok {
		t.Fatalf("should ask now, got %T", a.top())
	}
	touchShot(t, a, "car-ask")
	tapKey(a, 8) // NO
	a.carLooked(true, false)
	a.checkCar()
	if _, ok := a.top().(*Home); !ok {
		t.Fatalf("asked again after NO: %T", a.top())
	}
	if a.cfg.LinkOn || a.link.isRunning() {
		t.Error("NO must not start anything")
	}

	// YES turns Duo Link on (here nothing has to be left), and it stays on until it's turned off
	a.car = carWatch{}
	a.carLooked(true, false)
	a.checkCar()
	tapKey(a, 4)
	if _, ok := a.top().(*LinkGo); !ok || !a.link.isRunning() || !a.cfg.LinkOn {
		t.Fatalf("YES: %T, on %v", a.top(), a.cfg.LinkOn)
	}
	tapKey(a, 7) // TURN OFF
	if a.cfg.LinkOn || a.link.isRunning() {
		t.Error("TURN OFF should turn Duo Link off")
	}

	// nothing chosen, or turned off: never asks
	a.car = carWatch{}
	a.cfg.LinkFind = false
	a.carLooked(true, false)
	a.checkCar()
	if _, ok := a.top().(*Home); !ok {
		t.Error("asked though it's turned off")
	}
	// choosing the car's Wi-Fi: is it the stereo's own?
	answer := ""
	for _, key := range []int{4, 8} {
		carUse(a, "CarStereo_5F2A", func(join bool) { answer += fmt.Sprint(join, " ") })
		touchShot(t, a, "car-use")
		tapKey(a, key)
	}
	if answer != "true false " {
		t.Errorf("answers %q", answer)
	}
}

// ---- the clock ----

func TestClockSetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	t.Setenv("DSL_CONFIG", path)
	os.WriteFile(path, []byte("clock24=1\nlink_car=My = Car\n"), 0o644) // from before 0.23.0
	c := loadConfig()
	if c.Clock24 || c.LinkCar != "My = Car" || !c.LinkFind {
		t.Errorf("old settings: %+v", c)
	}
	c.Clock24 = true
	c.Save()
	if c = loadConfig(); !c.Clock24 || c.LinkCar != "My = Car" {
		t.Error("the new settings weren't kept")
	}
	for _, x := range []struct {
		h, m     int
		h12, h24 string
	}{{0, 5, "12:05 AM", "00:05"}, {9, 41, "9:41 AM", "09:41"}, {12, 0, "12:00 PM", "12:00"}, {23, 59, "11:59 PM", "23:59"}} {
		if got := fmtClock(&Config{}, x.h, x.m); got != x.h12 {
			t.Errorf("12-hour %d:%d: %q", x.h, x.m, got)
		}
		if got := fmtClock(&Config{Clock24: true}, x.h, x.m); got != x.h24 {
			t.Errorf("24-hour %d:%d: %q", x.h, x.m, got)
		}
	}
	jan := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	for zone, want := range map[string]string{"America/New_York": "New York (UTC-5)", "Asia/Kolkata": "Kolkata (UTC+5:30)",
		"America/St_Johns": "St Johns (UTC-3:30)", "Etc/UTC": "UTC (UTC+0)", "": "", "Nowhere/Land": "Nowhere/Land"} {
		if _, err := time.LoadLocation(zone); err != nil && zone != "Nowhere/Land" {
			t.Skip("no time zone data here")
		}
		if got := zoneLabel(zone, jan); got != want {
			t.Errorf("%s: %q, want %q", zone, got, want)
		}
	}
}

func TestClockShots(t *testing.T) {
	a, h := touchApp(t, 24)
	t.Setenv("DSL_NOW", "2026-11-30 22:48:00") // the widest time
	a.status.Battery, a.status.Charging = 100, true
	a.music = newMusicPlayer(true, func(string, bool) {})
	h.sel = 11
	touchShot(t, a, "clock-home-12")
	a.cfg.Clock24 = true
	touchShot(t, a, "clock-home-24")
	a.cfg.Clock24 = false
	a.push(clockPage(a))
	touchShot(t, a, "clock-settings")
	a.pop()
	pickZone(a, page("X", nil))
	touchShot(t, a, "clock-zones")
	a.pop()
	a.push(&Lock{})
	touchShot(t, a, "clock-lock")
}
