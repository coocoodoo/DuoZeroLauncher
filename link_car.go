package main

// Duo Link in the car: connecting with one key (L on the home screen), and noticing that you are
// in the car and offering to.
//
// Noticing needs a Wi-Fi network that is there when the car is (Settings > Duo Link > Car Wi-Fi):
// the stereo's own hotspot, say. While Duo Link isn't connected, Duo looks at the networks in
// range now and then, and when that one shows up it asks, once per arrival. The Cardputer's own
// "DuoLink-..." network can't be the sign: the Cardputer makes it, it isn't there to be found.
//
// What connecting does depends on "Connect over": with the Cardputer's own Wi-Fi that network is
// turned on and the stereo joins it; with a shared Wi-Fi the Cardputer joins the car's.
//
// Duo Link is on or off, whichever way it was turned on (the switch in Settings, L, YES): it stays
// on until it's turned off. Duo never leaves the Wi-Fi the Cardputer is on without asking
// (askLeave), and when a stereo has gone it asks whether to turn Duo Link off (linkGone) instead
// of doing it by itself. (0.23.0 to 0.28.0 had "trips" that turned it off on their own: the user
// found that confusing.)

import (
	"dslauncher/cp0"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	carLookIdle = 20 * time.Second // between looks while not on any Wi-Fi
	carLookBusy = time.Minute      // and while on one (a look interrupts it for a moment)
	carAway     = 10 * time.Minute // unseen this long means a new arrival next time
	carAskFor   = time.Minute      // how long the question stays up
	goneAsk     = 2 * time.Minute  // a stereo gone this long: ask whether to turn Duo Link off
)

// ---- noticing the car ----

// carWatch decides when to ask (UI thread only).
type carWatch struct {
	nextAt   time.Time
	looking  bool
	lastSeen time.Time
	asked    bool // already asked since arriving
	pending  bool // seen, but something was on screen; ask when it's gone
}

// saw takes in one look around and says whether to ask now.
func (w *carWatch) saw(now time.Time, inRange bool) bool {
	if w.asked && now.Sub(w.lastSeen) > carAway {
		w.asked = false
	}
	if !inRange {
		return false
	}
	w.lastSeen = now
	return !w.asked
}

// carScan looks for networks (a test puts a fake here): the names in range and the one in use.
var carScan = func() (inRange map[string]bool, inUse string, err error) {
	out, err := run(15*time.Second, "nmcli", "-t", "-f", "IN-USE,SSID", "dev", "wifi", "list", "--rescan", "auto")
	if err != nil {
		return nil, "", errors.New(firstLine(out, err))
	}
	inRange, inUse = parseCarScan(out)
	return inRange, inUse, nil
}

func parseCarScan(out string) (inRange map[string]bool, inUse string) {
	inRange = map[string]bool{}
	for _, l := range strings.Split(out, "\n") {
		f := splitNM(strings.TrimRight(l, "\r"))
		if len(f) < 2 || f[1] == "" {
			continue
		}
		inRange[f[1]] = true
		if f[0] == "*" {
			inUse = f[1]
		}
	}
	return inRange, inUse
}

// carWanted: Duo Link could connect but hasn't, and looking around is possible.
func (a *App) carWanted() bool {
	return a.cfg.LinkFind && a.cfg.LinkCar != "" && a.dimLevel < 2 && !a.linkWifiUp &&
		!a.linkStarting.Load() && a.link != nil && a.link.connected() == ""
}

// checkCar runs from the main loop.
func (a *App) checkCar() {
	w := &a.car
	if !a.carWanted() {
		w.pending = false
		return
	}
	now := time.Now()
	if w.pending {
		if now.Sub(w.lastSeen) > 2*carLookBusy {
			w.pending = false
		} else if a.canAskCar() {
			w.pending, w.asked = false, true
			a.askCar()
		}
		return
	}
	if a.sim || w.looking || now.Before(w.nextAt) {
		return
	}
	w.looking = true
	w.nextAt = now.Add(carLookIdle)
	if a.status.snapshot().SSID != "" {
		w.nextAt = now.Add(carLookBusy)
	}
	car := a.cfg.LinkCar
	go func() {
		seen, inUse, err := carScan()
		a.work <- func() {
			w.looking = false
			if err == nil && car == a.cfg.LinkCar {
				a.carLooked(seen[car], inUse == car)
			}
		}
	}()
}

// carLooked takes in a look around (UI thread).
func (a *App) carLooked(inRange, joined bool) {
	if !a.carWanted() {
		return
	}
	if a.car.saw(time.Now(), inRange) && !(joined && a.link.isRunning()) { // (waiting for the stereo already)
		a.car.pending = true
	}
}

// canAskCar: only over screens where a question doesn't get in the way. Never over the lock
// screen, typing, another question, a video or a transfer.
func (a *App) canAskCar() bool {
	if a.appRunning.Load() || a.busy() != "" || a.touch.on || a.lockIndex() >= 0 {
		return false
	}
	switch a.top().(type) {
	case *Home, *Settings, *RowList, *MusicNow, *MusicQueue, *MusicFiles, *MusicLib:
		return true
	}
	return false
}

func (a *App) askCar() {
	if a.dimLevel > 0 {
		a.wake()
	}
	a.lastKey = time.Now()
	a.snd.Play("notice")
	a.push(&CarAsk{ssid: a.cfg.LinkCar, until: time.Now().Add(carAskFor)})
}

// CarAsk is the question. Left alone it goes away after a minute.
type CarAsk struct {
	ssid  string
	until time.Time
}

func (v *CarAsk) Key(a *App, k cp0.Key) {
	switch {
	case k.Name == "ENTER" || k.Slot() == 0:
		a.pop()
		a.snd.Play("select")
		a.linkGo()
	case k.Back() || k.Slot() == 4:
		a.pop()
		a.snd.Play("back")
		a.notify("Press L on the home screen to connect later", false)
	}
}

func (v *CarAsk) Bar(a *App) []BarItem {
	return []BarItem{{"YES", artOK, false}, {}, {}, {}, {"NO", artNo, false}}
}

func (v *CarAsk) Animating(a *App) bool {
	if time.Now().After(v.until) && a.top() == View(v) {
		a.pop()
	}
	return false
}

func (v *CarAsk) Draw(a *App) {
	g, x, y, w, _ := linkBox(a, v, 100)
	g.textC(W/2, y+9, "DUO LINK DETECTED", cPictoEnter, 1, false)
	g.textC(W/2, y+27, "Your car's Wi-Fi is in range:", hex(0xb0b0b0), 1, false)
	g.textC(W/2, y+41, fit(v.ssid, (w-20)/2*2, 1, true), cWhite, 1, true)
	g.hline(x+30, y+57, w-60, hex(0x606060))
	g.textC(W/2, y+64, "Connect to your stereo now and", cWhite, 1, false)
	g.textC(W/2, y+77, "show this screen on it?", cWhite, 1, false)
}

// linkBox draws the screen below, dimmed, and a DS alert box h px tall on it.
func linkBox(a *App, v View, h int) (g *G, x, y, w, bh int) {
	a.drawBelow(v)
	g = a.g
	g.noClip()
	g.shade(0, 0, W, 132, cBlack, 0.35)
	x, w, y = 30, W-60, (132-h)/2
	g.dsAlert(x, y, w, h)
	return g, x, y, w, h
}

// ---- connecting ----

// ---- turning it on and off ----

// linkWifiNow is the Wi-Fi the Cardputer is on ("" if none); tests change it.
var linkWifiNow = func(a *App) string { return a.status.snapshot().SSID }

// linkLeaves says which Wi-Fi turning Duo Link on would take the Cardputer off ("" if none), and
// the one it would join instead ("" when it makes its own).
func (a *App) linkLeaves() (leave, join string) {
	on := linkWifiNow(a)
	if on == "" || a.linkWifiUp {
		return "", ""
	}
	if a.cfg.LinkWifi {
		if own, _ := a.link.hotspotCreds(); on == own {
			return "", ""
		}
		return on, ""
	}
	if car := a.cfg.LinkCar; car != "" && car != on {
		return on, car
	}
	return "", ""
}

// askLeave runs yes at once, or after asking if Duo Link would take the Cardputer off its Wi-Fi.
// no (if set) runs when the answer is no.
func (a *App) askLeave(yes, no func()) {
	leave, join := a.linkLeaves()
	if leave == "" {
		yes()
		return
	}
	msg := "To make its own Wi-Fi for the stereo, the Cardputer leaves " + leave +
		". It goes back when you turn Duo Link off."
	if join != "" {
		msg = "To reach the stereo, the Cardputer leaves " + leave + " and joins " + join + ", the stereo's Wi-Fi."
	}
	a.snd.Play("modal")
	a.push(&Confirm{title: "LEAVE WI-FI?", msg: msg, yes: yes, no: func() {
		if no != nil {
			no()
		}
		if a.cfg.LinkOn {
			a.notify("Nothing changed", false)
		} else {
			a.notify("Duo Link stays off", false)
		}
		a.refreshLinkPage()
	}})
}

// linkGo is the one way to turn Duo Link on: the switch in Settings, L on the home screen, YES to
// "Duo Link detected". Already on, it shows how far it got (with TURN OFF); with a stereo
// connected it offers to disconnect.
func (a *App) linkGo() {
	if n := a.link.connected(); n != "" {
		confirm(a, "DUO LINK", n+" is showing this screen. Disconnect it and turn Duo Link off?", func() {
			a.linkOff(true)
		})
		return
	}
	a.car.asked, a.car.lastSeen, a.car.pending = true, time.Now(), false // no need to ask on this stay
	a.askLeave(a.linkConnect, nil)
}

// linkConnect turns Duo Link on (it stays on until it's turned off) and shows LinkGo.
func (a *App) linkConnect() {
	a.cfg.LinkOn = true
	a.save()
	a.gone = linkGone{}
	v := &LinkGo{over: a.cfg.LinkWifi, t0: time.Now()}
	a.snd.Play("open")
	a.push(v)
	if err := a.link.start(); err != nil {
		v.fail(a, "Duo Link can't start: "+err.Error())
		return
	}
	a.refreshLinkPage()
	if a.sim || a.linkStarting.Load() {
		return // (its Wi-Fi is on its way up already: LinkGo shows when it is)
	}
	if a.cfg.LinkWifi {
		if a.linkWifiUp {
			return
		}
		a.startLinkWifi(false, func(err error) {
			switch {
			case !a.cfg.LinkOn: // turned off meanwhile
				a.stopLinkWifi()
			case err != nil:
				v.fail(a, err.Error())
			}
		})
		return
	}
	car := a.cfg.LinkCar
	if car == "" { // just the Wi-Fi the Cardputer is on
		if primaryIP() == "" {
			v.fail(a, "The Cardputer isn't on any Wi-Fi. Join the stereo's Wi-Fi first, or set Connect over to CARDPUTER WI-FI.")
			return
		}
		v.joined = true
		return
	}
	a.linkStarting.Store(true)
	go func() {
		err := joinCar(car)
		a.linkStarting.Store(false)
		a.work <- func() {
			a.status.refresh(false)
			if err != nil {
				v.fail(a, err.Error())
				return
			}
			v.joined = true
			a.dirty = true
		}
	}()
}

// linkOff turns Duo Link off, and its Wi-Fi: the Cardputer goes back to its usual one.
func (a *App) linkOff(say bool) {
	wifi := a.linkWifiUp
	a.cfg.LinkOn = false
	a.save()
	a.stopLink()
	a.gone = linkGone{}
	a.car.asked, a.car.lastSeen = true, time.Now() // still in the car: don't ask again right away
	a.refreshLinkPage()
	switch {
	case !say:
	case wifi:
		a.notify("Duo Link is off: back to your usual Wi-Fi", false)
	default:
		a.notify("Duo Link is off", false)
	}
}

// ---- the stereo has gone ----

// linkGone notices a stereo leaving, to ask once whether to turn Duo Link off (UI thread only).
type linkGone struct {
	name  string    // the stereo that was connected ("" none yet)
	since time.Time // when it left (zero: it's still there)
	asked bool
}

// left takes in who is connected now and says whether it's time to ask.
func (g *linkGone) left(now time.Time, connected string) bool {
	if connected != "" {
		*g = linkGone{name: connected}
		return false
	}
	if g.name == "" || g.asked {
		return false
	}
	if g.since.IsZero() {
		g.since = now
	}
	return now.Sub(g.since) >= goneAsk
}

// checkGone runs from the main loop. It never wakes the screen: the question waits until the
// screen is on, over a screen where it doesn't get in the way.
func (a *App) checkGone() {
	if a.link == nil || !a.cfg.LinkOn {
		a.gone = linkGone{}
		return
	}
	if !a.gone.left(time.Now(), a.link.connected()) || a.dimLevel > 0 || !a.canAskCar() {
		return
	}
	a.gone.asked = true
	a.snd.Play("notice")
	a.push(&LinkGoneAsk{name: a.gone.name, wifi: a.linkWifiUp})
}

// LinkGoneAsk: the stereo left a while ago; turn Duo Link off? It goes away if the stereo comes back.
type LinkGoneAsk struct {
	name string
	wifi bool // the Cardputer's own Wi-Fi is on
}

func (v *LinkGoneAsk) Key(a *App, k cp0.Key) {
	switch {
	case k.Name == "ENTER" || k.Slot() == 0:
		a.pop()
		a.snd.Play("select")
		a.linkOff(true)
	case k.Back() || k.Slot() == 4:
		a.pop()
		a.snd.Play("back")
		a.notify("Duo Link stays on. Press L to turn it off", false)
	}
}

func (v *LinkGoneAsk) Bar(a *App) []BarItem {
	return []BarItem{{"TURN OFF", artOK, false}, {}, {}, {}, {"KEEP ON", artNo, false}}
}

func (v *LinkGoneAsk) Animating(a *App) bool {
	if a.link.connected() != "" && a.top() == View(v) {
		a.pop()
	}
	return false
}

func (v *LinkGoneAsk) Draw(a *App) {
	g, x, y, w, _ := linkBox(a, v, 100)
	g.textC(W/2, y+9, "DUO LINK", cPictoEnter, 1, false)
	g.textC(W/2, y+27, fit(v.name, w-20, 1, false), cWhite, 1, false)
	g.textC(W/2, y+41, "isn't connected any more.", hex(0xb0b0b0), 1, false)
	g.hline(x+30, y+57, w-60, hex(0x606060))
	if v.wifi {
		g.textC(W/2, y+64, "Turn Duo Link off and go back", cWhite, 1, false)
		g.textC(W/2, y+77, "to your usual Wi-Fi?", cWhite, 1, false)
	} else {
		g.textC(W/2, y+70, "Turn Duo Link off?", cWhite, 1, false)
	}
}

// joinCar joins the car's Wi-Fi with its saved password, unless the Cardputer is on it already.
func joinCar(ssid string) error {
	inRange, inUse, err := carScan()
	if err != nil {
		return err
	}
	if inUse == ssid {
		return nil
	}
	if !inRange[ssid] {
		return fmt.Errorf("%s isn't in range. Is the stereo on, with its Wi-Fi?", ssid)
	}
	if conn := savedSSIDs()[ssid]; conn != "" {
		return connectSaved(conn)
	}
	return fmt.Errorf("No password is saved for %s. Choose it again in Settings > Duo Link > Car Wi-Fi.", ssid)
}

// LinkGo shows how far connecting has got, and closes itself once the stereo shows the screen.
type LinkGo struct {
	over   bool // over the Cardputer's own Wi-Fi
	joined bool // on the shared Wi-Fi
	t0     time.Time
	doneAt time.Time
	err    string
}

func (v *LinkGo) fail(a *App, why string) {
	if v.err != "" {
		return
	}
	v.err = why
	if a.cfg.LinkOn { // half on helps nobody: off, and the switch shows it
		a.linkOff(false)
		v.err += " Duo Link is off."
	}
	if a.top() == View(v) {
		a.snd.Play("error")
	} else {
		a.notify("Duo Link: "+why, true)
	}
	a.dirty = true
}

func (v *LinkGo) Key(a *App, k cp0.Key) {
	switch {
	case v.err != "" || !v.doneAt.IsZero():
		if k.Name == "ENTER" || k.Slot() == 0 || k.Back() || k.Slot() == 4 {
			a.snd.Play("back")
			a.pop()
		}
	case k.Slot() == 3: // TURN OFF (never on 8: 8 goes back everywhere)
		a.snd.Play("back")
		a.pop()
		a.linkOff(true)
	case k.Name == "ENTER" || k.Slot() == 0: // Duo Link stays on, waiting behind whatever comes next
		a.snd.Play("select")
		a.pop()
	case k.Back() || k.Slot() == 4:
		a.snd.Play("back")
		a.pop()
	}
}

func (v *LinkGo) Bar(a *App) []BarItem {
	if v.err != "" || !v.doneAt.IsZero() {
		return []BarItem{{"OK", artOK, false}, {}, {}, {}, {}}
	}
	return []BarItem{{"HIDE", artOK, false}, {}, {}, {"TURN OFF", artNo, false}, {}}
}

func (v *LinkGo) Animating(a *App) bool {
	if v.err != "" {
		return false
	}
	if v.doneAt.IsZero() && a.link.connected() != "" {
		v.doneAt = time.Now()
		a.snd.Play("launch")
	}
	if !v.doneAt.IsZero() && time.Since(v.doneAt) > 1500*time.Millisecond && a.top() == View(v) {
		a.pop()
		return false
	}
	return true
}

func (v *LinkGo) Draw(a *App) {
	g, x, y, w, _ := linkBox(a, v, 108)
	g.textC(W/2, y+9, "DUO LINK", cPictoEnter, 1, false)
	grey := hex(0xb0b0b0)
	if v.err != "" {
		g.textC(W/2, y+25, "Couldn't connect", hex(0xff8080), 1, false)
		for i, l := range wrap(v.err, w-24, false) {
			if i < 5 {
				g.textC(W/2, y+40+i*12, l, cWhite, 1, false)
			}
		}
		return
	}
	name := a.link.connected()
	wifi := a.linkWifiUp
	steps := [3]string{"Turning on the Cardputer's Wi-Fi", "Waiting for the stereo", ""}
	if wifi {
		ssid, _ := a.link.hotspotCreds()
		steps[0] = "Wi-Fi on: " + ssid
	}
	if !v.over {
		wifi = v.joined
		steps[0] = "Joining the car's Wi-Fi"
		if a.cfg.LinkCar != "" {
			steps[0] = "Joining " + a.cfg.LinkCar
		}
		if wifi {
			steps[0] = "On the stereo's Wi-Fi"
		}
	}
	wifi = wifi || name != ""
	if name != "" {
		steps[1] = name + " is connected"
	}
	row := func(i int, done, now bool) {
		ry := y + 32 + i*20
		switch {
		case done:
			g.glyph(x+18, ry+4, artOK, 1, hex(0x45d66b))
		case now:
			g.dsLoading(x+13, ry-1, a.t)
		default:
			g.rect(x+16, ry+2, 4, 4, grey)
		}
		c := grey
		if done || now {
			c = cWhite
		}
		g.text(x+32, ry, fit(steps[i], w-42, 1, false), c, 1, false)
	}
	row(0, wifi, !wifi)
	row(1, name != "", wifi && name == "")
	switch {
	case name != "":
		g.textC(W/2, y+82, "This screen is on your stereo now.", cWhite, 1, false)
	case wifi && time.Since(v.t0) > 15*time.Second:
		g.textC(W/2, y+75, "Open Duo Link on the stereo. It has", grey, 1, false)
		g.textC(W/2, y+88, "to be on this Wi-Fi network too.", grey, 1, false)
	default:
		g.textC(W/2, y+82, "Duo Link on the stereo connects by itself.", grey, 1, false)
	}
}

// ---- choosing the car's Wi-Fi ----

// carUse asks whether the Cardputer should join the chosen network. If the stereo makes it and
// the Cardputer made its own as well, neither would be on the other's: most stereos can't make
// a network and join one at the same time.
func carUse(a *App, ssid string, done func(join bool)) {
	a.snd.Play("modal")
	a.push(&Confirm{title: "IS IT THE STEREO'S WI-FI?",
		msg: "Does the stereo make " + ssid + " itself? YES: the Cardputer joins it to connect. " +
			"NO: Duo only uses it to know you're in the car.",
		yes: func() { done(true) }, no: func() { done(false) }})
}

// pickCar lists the networks in range to choose the car's.
func pickCar(a *App, parent *RowList) {
	set := func(a *App, ssid string) {
		a.cfg.LinkCar = strings.TrimSpace(ssid)
		a.cfg.LinkFind = a.cfg.LinkFind || a.cfg.LinkCar != ""
		a.car = carWatch{looking: a.car.looking, asked: true, lastSeen: time.Now()} // it's in range now: no need to ask
		a.save()
		parent.Refresh(a, parent)
		a.refreshLinkPage()
	}
	typeIt := func(a *App) {
		a.push(newInput("CAR WI-FI", "Network name (SSID)", a.cfg.LinkCar, 32, false, func(s string) { set(a, s) }))
	}
	var nets []Network
	a.background("Looking for networks...", func() error {
		if hotspotActive() {
			return errLinkWifiOn
		}
		var err error
		nets, err = scanWifi()
		return err
	}, func(err error) {
		l := page("CAR WI-FI", artWifi)
		own, _ := a.link.hotspotCreds()
		for _, n := range nets {
			n := n
			if n.SSID == own {
				continue
			}
			tag := fmt.Sprintf("%d%%", n.Signal)
			if n.SSID == a.cfg.LinkCar {
				tag = "CHOSEN"
			} else if n.Saved {
				tag += " SAVED"
			}
			l.Rows = append(l.Rows, &Row{Label: n.SSID, Kind: rowAction, Value: tag, Do: func(a *App, r *Row) {
				done := func() {
					set(a, n.SSID)
					a.notify("Duo offers to connect when "+n.SSID+" is near", false)
				}
				carUse(a, n.SSID, func(join bool) {
					if !join {
						a.pop()
						done()
						return
					}
					shared := func() {
						a.pop()
						a.cfg.LinkWifi = false // done saves it
						done()
					}
					// Duo has to be able to join it later, so its password is needed now
					if n.Saved || n.InUse {
						shared()
						return
					}
					connect := func(pw string) {
						joinNetwork(a, n.SSID, func() error { return connectWifi(n.SSID, pw, false) }, shared)
					}
					if !n.Secure {
						connect("")
						return
					}
					a.push(newInput("PASSWORD", "Password for "+n.SSID, "", 63, true, connect))
				})
			}})
		}
		l.Rows = append(l.Rows, &Row{Label: "Type its name", Kind: rowLink, Do: func(a *App, r *Row) {
			a.pop()
			typeIt(a)
		}})
		if a.cfg.LinkCar != "" {
			l.Rows = append(l.Rows, &Row{Label: "None", Kind: rowAction, Do: func(a *App, r *Row) {
				a.pop()
				set(a, "")
			}})
		}
		l.Footer = "A network that's only there when the car is"
		if err == errLinkWifiOn {
			l.Footer = "Turn Duo Link off first to see networks in range"
		} else if err != nil {
			l.Footer = "Scan failed: " + err.Error()
		}
		a.push(l)
	})
}
