package main

// Desktop mode: the Raspberry Pi desktop on an HDMI screen, while Duo stays on the small one.
//
// The HDMI port and the small screen are separate display devices, and M5's udev rules keep the
// small screen and the built-in keyboard out of the desktop's seat, so both can run at once.
// duo-desktop.service (device/duo-desktop.service, put in by the Doctor's "desktop" change)
// runs labwc as the user on screen 7; a polkit rule lets Duo start and stop that service and
// nothing else. lightdm is never used: its login can still be the first-time setup wizard,
// which changes accounts.
//
// Duo asks when a screen is plugged in, shows memory, battery and USB while the desktop runs
// (DeskView), is its keyboard and mouse if wanted (desktop_input.go), keeps it open when the
// cable comes out, and cleans up what it leaves behind.

import (
	"dslauncher/cp0"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	deskService = "duo-desktop.service"
	deskUnit    = "/etc/systemd/system/duo-desktop.service"
	deskScript  = "/usr/local/lib/duo-desktop"
	deskRule    = "/etc/polkit-1/rules.d/49-duo-desktop.rules"

	deskNeeds   = 130 // MB free to start without asking
	deskLow     = 45  // MB free: warn
	deskLowOver = 75  // MB free: warn again if it gets low after this

	deskAskFor   = time.Minute
	deskSettle   = 10 * time.Second // unplugged for less than this isn't a new screen (a TV waking up)
	deskUnplug   = 30 * time.Second // unplugged this long: ask whether to close the desktop
	deskPoll     = 3 * time.Second
	deskAwayType = 10 * time.Minute // no key passed on for this long: the keys are Duo's again
)

// deskModes are the picture sizes on offer, the default first. The service's script knows the
// same ones and reads the choice from the file desktop-mode.
var deskModes = []string{"1280x720", "1920x1080"}

// deskHost is the Cardputer's side (tests put fakes here). start, stop and leftovers are slow.
var deskHost = struct {
	available func() bool // this system has an HDMI port and the desktop's programs
	plugged   func() bool // a screen is on the HDMI port
	running   func() bool
	login     func() bool // lightdm is running
	start     func() error
	stop      func() error
	setMode   func(mode string) error // the picture size, on the desktop that's running
	leftovers func() []string         // background services of the kind a desktop starts
	clean     func(units []string)    // stop these, and forget the desktop's display
	memFree   func() int              // MB, -1 unknown
	usb       func() deskUSB
	input     func(name string, keys, rels []int) (deskSink, error)
}{
	available: deskAvailable,
	plugged:   hdmiPlugged,
	running:   func() bool { return serviceActive(deskService) },
	login:     func() bool { return serviceActive("lightdm.service") },
	start:     deskServiceStart,
	stop:      deskServiceStop,
	leftovers: deskLeftovers,
	clean:     deskClean,
	setMode:   deskSetMode,
	memFree:   memAvailable,
	usb:       func() deskUSB { return readDeskUSB("/sys/bus/usb/devices", "/proc/bus/input/devices") },
	input:     newUinput,
}

// ---- the Cardputer's side ----

// hdmiStatusFiles are the HDMI ports' status files, found by name: card numbers can change when
// the Cardputer starts.
func hdmiStatusFiles() []string {
	f, _ := filepath.Glob("/sys/class/drm/card*-HDMI-A-1/status")
	return f
}

func hdmiPlugged() bool {
	for _, f := range hdmiStatusFiles() {
		if readTrim(f) == "connected" {
			return true
		}
	}
	return false
}

func deskAvailable() bool {
	return len(hdmiStatusFiles()) > 0 && fileExists("/usr/bin/labwc") && fileExists("/usr/bin/wlr-randr")
}

func serviceActive(unit string) bool {
	out, _ := run(5*time.Second, "systemctl", "is-active", unit)
	s := strings.TrimSpace(out)
	return s == "active" || s == "activating" || s == "deactivating"
}

func deskServiceStart() error {
	out, err := run(30*time.Second, "systemctl", "--no-ask-password", "start", deskService)
	if err != nil {
		low := strings.ToLower(out)
		if strings.Contains(low, "authentication") || strings.Contains(low, "access denied") || strings.Contains(low, "not authorized") {
			return errors.New("Duo isn't allowed to start it. Choose Set up again in Settings > Desktop.")
		}
		return errors.New(deskWhy(firstLine(out, err)))
	}
	// started isn't enough: wait until the desktop answers on its socket
	for i := 0; i < 40; i++ {
		time.Sleep(500 * time.Millisecond)
		if !serviceActive(deskService) {
			return errors.New(deskWhy("The desktop closed right after starting"))
		}
		if s, _ := filepath.Glob(filepath.Join(runtimeDir(), "wayland-?")); len(s) > 0 && i >= 2 {
			return nil
		}
	}
	return nil // slow, but running
}

// deskWhy is the last thing the desktop or systemd said about it, else def.
func deskWhy(def string) string {
	out, err := run(5*time.Second, "journalctl", "-u", deskService, "-n", "6", "--since", "-1min", "-o", "cat", "--no-pager")
	if err != nil {
		return def
	}
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "No HDMI") || strings.HasPrefix(l, "The normal desktop login") {
			return l + "."
		}
	}
	return def
}

func deskServiceStop() error {
	out, err := run(40*time.Second, "systemctl", "--no-ask-password", "stop", deskService)
	if err != nil {
		return errors.New(firstLine(out, err))
	}
	return nil
}

// deskSetMode sets the picture size on the desktop that's running (slow). Just after the cable
// goes in the desktop may not have the screen yet, so it tries for a few seconds.
func deskSetMode(mode string) error {
	err := errors.New("no desktop")
	for i := 0; i < 5; i++ {
		time.Sleep(1500 * time.Millisecond)
		socks, _ := filepath.Glob(filepath.Join(runtimeDir(), "wayland-?"))
		if len(socks) == 0 {
			continue
		}
		var out string
		out, err = run(8*time.Second, "env", "XDG_RUNTIME_DIR="+runtimeDir(), "WAYLAND_DISPLAY="+filepath.Base(socks[0]),
			"wlr-randr", "--output", "HDMI-A-1", "--mode", mode)
		if err == nil {
			return nil
		}
		err = errors.New(firstLine(out, err))
	}
	return err
}

func runtimeDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return fmt.Sprintf("/run/user/%d", os.Getuid())
}

// deskUnits match the background services a desktop starts and leaves running, about 35 MB.
// They start again by themselves whenever something needs them.
var deskUnits = []string{"gvfs-*.service", "xdg-desktop-portal*.service", "xdg-document-portal.service", "xdg-permission-store.service"}

func deskLeftovers() []string {
	out, _ := run(8*time.Second, "systemctl", append([]string{"--user", "list-units", "--plain", "--no-legend", "--state=active"}, deskUnits...)...)
	var units []string
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 && strings.HasSuffix(f[0], ".service") {
			units = append(units, f[0])
		}
	}
	return units
}

func deskClean(units []string) {
	if len(units) > 0 {
		run(20*time.Second, "systemctl", append([]string{"--user", "stop"}, units...)...)
	}
	run(5*time.Second, "systemctl", "--user", "reset-failed", "xdg-desktop-portal*")
	// or programs started later would look for a desktop that's gone
	run(5*time.Second, "systemctl", "--user", "unset-environment", "WAYLAND_DISPLAY", "DISPLAY", "XAUTHORITY")
}

// deskNew are the units that weren't there before.
func deskNew(before, after []string) []string {
	was := map[string]bool{}
	for _, u := range before {
		was[u] = true
	}
	var out []string
	for _, u := range after {
		if !was[u] {
			out = append(out, u)
		}
	}
	return out
}

func memAvailable() int {
	for _, l := range strings.Split(readTrim("/proc/meminfo"), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "MemAvailable:" {
			return atoi(f[1]) / 1024
		}
	}
	return -1
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// deskUSB is what's on the USB ports. host: the USB switch is on the right. The Cardputer has a
// hub inside, so something always shows then.
type deskUSB struct{ host, mouse, keyboard bool }

func readDeskUSB(devices, inputs string) deskUSB {
	var u deskUSB
	ents, _ := os.ReadDir(devices)
	for _, e := range ents {
		if n := e.Name(); strings.Contains(n, "-") && !strings.Contains(n, ":") {
			u.host = true
		}
	}
	for _, dev := range strings.Split(strings.ReplaceAll(readTrim(inputs), "\r", ""), "\n\n") {
		if !strings.Contains(dev, "Phys=usb-") {
			continue
		}
		for _, l := range strings.Split(dev, "\n") {
			if strings.HasPrefix(l, "H: Handlers=") {
				u.mouse = u.mouse || strings.Contains(l, "mouse")
				// a mouse's receiver often says it's a keyboard too (its buttons)
				u.keyboard = u.keyboard || strings.Contains(l, "kbd") && !strings.Contains(l, "mouse")
			}
		}
	}
	return u
}

// ---- the Doctor's part ----

// desktopUnitFile is the service as installed for a user. It names the permission rule's
// checksum: the rule's folder can't be read, and it's put in first, so the right service means
// the right rule.
func desktopUnitFile(user string) string {
	s := strings.Replace(deviceFile("duo-desktop.service"), "@RULE@", shortSum(deviceFile("49-duo-desktop.rules")), 1)
	return strings.Replace(s, "\nUser=pi\n", "\nUser="+user+"\n", 1)
}

// desktopTouched: some of it is there, or the Doctor put it in.
func desktopTouched() bool {
	_, did := loadDocManifest().Applied["desktop"]
	return did || fileExists(deskUnit) || fileExists(deskScript)
}

// desktopCheck looks at what desktop mode needs.
func desktopCheck() *docCheck {
	me := userName()
	c := &docCheck{Key: "desktop", Section: "System", Name: "Desktop mode", Root: true,
		What:    "Lets Duo start and stop a desktop on an HDMI screen, with the Cardputer's keyboard as its keyboard and mouse.",
		Why:     "desktop mode can't start",
		rootArg: "desktop:" + me, undoArg: "undo-desktop"}
	unit, script := compareFile(deskUnit, desktopUnitFile(me)), compareFile(deskScript, deviceFile("duo-desktop"))
	switch {
	case !nameRE.MatchString(me):
		c.State = docInfo
		c.Help = "Your user name (" + me + ") can't go in the permission rule, so desktop mode can't be set up."
	case unit == fileMissing || script == fileMissing:
		c.State, c.Detail = docFix, "not set up"
	case unit != fileSame || script != fileSame:
		c.State, c.Detail = docUpdate, "differs from Duo's copy"
	default:
		c.State, c.Detail = docOK, "set up"
	}
	return c
}

// deskReady says whether it's set up (a test puts a fake here).
var deskReady = func() bool { return desktopCheck().State == docOK }

// deskSetup explains the setup, does it after the password, then runs then.
func (a *App) deskSetup(then func()) {
	c := desktopCheck()
	if c.State == docInfo {
		alert(a, "DESKTOP", c.Help)
		return
	}
	a.snd.Play("modal")
	a.push(&DocText{title: "SET UP DESKTOP MODE", art: artScreen, act: "SET UP", keyOnly: true, paras: []string{
		"Desktop mode shows the Raspberry Pi desktop on an HDMI screen, while Duo stays here. Press 4 to set it up. It needs your password once.",
		"", "What it adds:",
		"- A service that runs the desktop as you. It never starts by itself.",
		"- Permission for Duo to start and stop that service, and nothing else.",
		"- The Cardputer's keyboard as the desktop's keyboard and mouse, only while the desktop runs.",
		"", "To take it out again: Settings > Doctor > Desktop mode.",
	}, do: func(a *App) {
		a.withSudo("Needed to set up desktop mode", func(pw string) {
			var res docResult
			a.background("Setting up desktop mode...", func() error {
				res = doctorFix([]*docCheck{c}, func(args ...string) (string, error) { return runSudo(pw, 60*time.Second, args...) })
				return nil
			}, func(error) {
				now := desktopCheck()
				doctorLog("-- desktop setup: "+now.Detail, strings.Join(res.errs, "; "))
				if !res.ok["desktop"] || now.State != docOK {
					why := strings.Join(res.errs, ". ")
					if why == "" {
						why = now.Detail
					}
					alert(a, "NOT SET UP", "Desktop mode couldn't be set up ("+why+"). The log has more: "+tilde(doctorLogPath()))
					return
				}
				then()
			})
		})
	}})
}

// ---- state (UI thread) ----

type deskState struct {
	known   bool // the first look has started
	ready   bool // it's known whether a desktop runs already
	running bool // the desktop is running
	busy    bool // it's starting or stopping
	since   time.Time
	before  []string // what was running before it (deskLeftovers)
	in      *deskInput
	inErr   string // why the Cardputer can't be its keyboard

	plugged  bool
	lostAt   time.Time // when the screen was unplugged
	asked    bool      // asked about this screen
	pending  bool      // ask when nothing is in the way
	offerOut bool      // asked whether to close the desktop since it was unplugged

	lookAt  time.Time
	pollAt  time.Time
	polling bool
	lowWarn bool
	lowAt   time.Time
	free    int // MB
	usb     deskUSB
}

// openDesktop opens the controls, or starts the desktop.
func (a *App) openDesktop() {
	if a.desk.running {
		a.showDesk()
		return
	}
	a.startDesktop()
}

// showDesk shows the controls (once). Never over the lock screen: that would go round the PIN.
func (a *App) showDesk() {
	if a.lockIndex() >= 0 {
		return
	}
	for i, v := range a.stack {
		if _, ok := v.(*DeskView); ok {
			a.stack = a.stack[:i+1]
			a.dirty = true
			a.syncText()
			return
		}
	}
	a.push(&DeskView{})
}

func (a *App) startDesktop() {
	d := &a.desk
	a.desk.asked, a.desk.pending = true, false
	switch {
	case d.running:
		a.showDesk()
		return
	case d.busy:
		a.notify("One moment: it's still starting or closing", false)
		return
	case !deskHost.available():
		alert(a, "DESKTOP", "This system has no HDMI port, or no Raspberry Pi desktop installed.")
		return
	case !deskHost.plugged():
		alert(a, "NO SCREEN FOUND", "Plug in an HDMI cable, turn the screen on and choose its HDMI input. Then try again.")
		return
	case !deskReady():
		a.deskSetup(a.startDesktop)
		return
	case deskHost.login():
		alert(a, "DESKTOP", "The normal desktop login (lightdm) is running. Both can't use the screen at once.")
		return
	}
	if free := deskHost.memFree(); free >= 0 && free < deskNeeds {
		confirm(a, "LOW ON MEMORY", fmt.Sprintf("Only %d MB is free, and the desktop needs about %d MB. Close other apps first, or start it anyway?", free, deskNeeds),
			a.deskGo)
		return
	}
	a.deskGo()
}

func (a *App) deskGo() {
	d := &a.desk
	if d.busy || d.running {
		return
	}
	writeFileAtomic(filepath.Join(filepath.Dir(configPath()), "desktop-mode"), a.cfg.DeskMode+"\n", 0o644)
	d.busy = true
	var before []string
	a.deskJob("Starting the desktop...", func() error {
		before = deskHost.leftovers()
		err := deskHost.start()
		if err != nil {
			deskTidy(before)
		}
		return err
	}, func(err error) {
		if err != nil {
			alert(a, "DESKTOP DIDN'T START", err.Error())
			return
		}
		a.deskStarted(before)
		a.snd.Play("launch")
		a.showDesk()
	})
}

// deskJob runs a start or stop with the busy screen. Unlike background alone, done always runs:
// after Esc the desktop still starts or stops, and Duo has to know.
func (a *App) deskJob(msg string, job func() error, done func(err error)) {
	a.background(msg, func() error {
		err := job()
		a.work <- func() {
			a.desk.busy = false
			a.busyMu.Lock() // (its own message goes first, so done can show something)
			if a.busyText == msg {
				a.busyText = ""
				a.jobGen++
			}
			a.busyMu.Unlock()
			done(err)
			a.dirty = true
		}
		return nil
	}, nil)
}

// deskStarted notes that the desktop runs (also one an earlier Duo started: before is nil).
func (a *App) deskStarted(before []string) {
	d := &a.desk
	d.running, d.since, d.before = true, time.Now(), before
	d.offerOut, d.lowWarn = false, false
	d.pollAt = time.Now().Add(deskPoll)
	d.free, d.usb = deskHost.memFree(), deskHost.usb() // shown at once; kept up to date by checkDesktop
	a.deskInputOn()
}

// deskInputOn makes the virtual keyboard and mouse.
func (a *App) deskInputOn() {
	d := &a.desk
	if d.in != nil {
		return
	}
	in, err := newDeskInput(deskHost.input, func() { a.poke.Store(true) })
	if err != nil {
		d.inErr = err.Error()
		return
	}
	d.in, d.inErr = in, ""
	if rk, ok := a.keys.(realKeys); ok {
		rk.k.SetRaw(in.key)
	}
}

// deskFree gives the keys back to Duo.
func (a *App) deskFree() { a.desk.in.set(deskOff) }

// deskEnded puts Duo back after the desktop closed. asked: Duo closed it, and has tidied up;
// else that's done here, and another desktop can't start until it is.
func (a *App) deskEnded(asked bool) {
	d := &a.desk
	if !d.running {
		return
	}
	d.running = false
	if rk, ok := a.keys.(realKeys); ok {
		rk.k.SetRaw(nil)
	}
	d.in.close()
	d.in = nil
	if !asked {
		d.busy = true
		before := d.before
		go func() {
			deskTidy(before)
			a.work <- func() { d.busy = false }
		}()
	}
	keep := a.stack[:0:0] // the controls go, wherever they are (the lock screen over them stays)
	for _, v := range a.stack {
		if _, ok := v.(*DeskView); !ok {
			keep = append(keep, v)
		}
	}
	a.stack = keep
	a.syncText()
	a.dirty = true
	if asked {
		a.notify("The desktop is closed", false)
	} else {
		a.notify("The desktop closed by itself", true)
	}
}

// deskTidy stops what the desktop started and left running. Never while another one starts: it
// would take that one's settings away (deskState.busy).
func deskTidy(before []string) {
	deskHost.clean(deskNew(before, deskHost.leftovers()))
}

// stopDesktop asks first: what's open on the desktop closes without asking.
func (a *App) stopDesktop() {
	confirm(a, "CLOSE THE DESKTOP?", "Save your work on it first. Everything open on the desktop closes without asking.", func() {
		d := &a.desk
		if d.busy || !d.running {
			return
		}
		d.busy = true
		before := d.before
		a.deskJob("Closing the desktop...", func() error {
			err := deskHost.stop()
			if err == nil {
				deskTidy(before)
			}
			return err
		}, func(err error) {
			if err != nil {
				alert(a, "DESKTOP", "It couldn't be closed: "+err.Error())
				return
			}
			a.deskEnded(true)
		})
	})
}

// checkDesktop runs from the main loop: the HDMI port, the desktop, its memory.
func (a *App) checkDesktop() {
	if a.sim {
		return
	}
	d := &a.desk
	now := time.Now()
	if now.Before(d.lookAt) {
		return
	}
	d.lookAt = now.Add(700 * time.Millisecond)
	if !d.known {
		d.known = true
		if !deskHost.available() {
			d.lookAt = now.Add(1000 * time.Hour)
			return
		}
		go func() {
			on := deskHost.running() // started before Duo restarted
			a.work <- func() {
				d.ready = true
				if on && !d.running && !d.busy {
					a.deskStarted(nil)
				}
			}
		}()
	}
	if !d.ready {
		return // or Duo could ask to start one that's running
	}
	a.deskLook(now, deskHost.plugged())
	if !d.running || d.busy {
		return
	}
	if !d.polling && now.After(d.pollAt) {
		d.polling, d.pollAt = true, now.Add(deskPoll)
		go func() {
			alive, usb := deskHost.running(), deskHost.usb()
			a.work <- func() {
				d.polling = false
				d.usb = usb
				if !alive && d.running && !d.busy {
					a.deskEnded(false)
				}
				a.dirty = true
			}
		}()
	}
	a.deskMemory(now, deskHost.memFree())
	a.deskKeysCheck(now)
}

// deskLook takes in whether a screen is plugged in.
func (a *App) deskLook(now time.Time, plugged bool) {
	d := &a.desk
	if plugged != d.plugged {
		d.plugged = plugged
		a.dirty = true
		if plugged {
			if now.Sub(d.lostAt) > deskSettle {
				d.asked = false
			}
			d.offerOut = false
			d.pending = a.cfg.DeskAsk && !d.asked && !d.running
			if d.running && !d.lostAt.IsZero() {
				// the screen comes back at its own size (1080p, say): more memory, and slower
				go deskHost.setMode(a.cfg.DeskMode)
			}
		} else {
			d.lostAt, d.pending = now, false
			if v, ok := a.top().(*DeskAsk); ok && !d.running {
				v.until = time.Time{}
				a.dirty = true
			}
		}
	}
	switch {
	case d.pending && (d.running || d.busy):
		d.pending = false
	case d.pending && a.canInterrupt():
		d.pending, d.asked = false, true
		if a.dimLevel > 0 {
			a.wake()
		}
		a.lastKey = now
		a.snd.Play("notice")
		a.push(&DeskAsk{until: now.Add(deskAskFor)})
	case d.running && !plugged && !d.offerOut && now.Sub(d.lostAt) > deskUnplug && a.canInterrupt():
		d.offerOut = true // the desktop is never closed by itself: it could have unsaved work
		a.snd.Play("notice")
		a.push(&Confirm{title: "HDMI IS UNPLUGGED", msg: "The desktop is still open, with your work. Close it? Choose No to keep it open, and plug the cable back in.",
			yes: a.stopDesktop})
	}
}

// deskMemory warns when memory gets low, before Linux has to close something.
func (a *App) deskMemory(now time.Time, free int) {
	d := &a.desk
	if free/5 != d.free/5 {
		a.dirty = true
	}
	d.free = free
	switch {
	case free < 0:
	case free > deskLowOver:
		d.lowWarn = false
	case free < deskLow && !d.lowWarn && now.Sub(d.lowAt) > time.Minute:
		d.lowWarn, d.lowAt = true, now
		a.notify(fmt.Sprintf("Memory is low (%d MB): close something on the desktop", free), true)
	}
}

// deskKeysCheck: keys passed on to the desktop keep the Cardputer awake, and Duo takes them
// back when something else is in front, or after a while.
func (a *App) deskKeysCheck(now time.Time) {
	in := a.desk.in
	if in.now() == deskOff {
		return
	}
	last := time.UnixMilli(in.lastAt.Load())
	_, front := a.top().(*DeskView)
	if !front || a.dimLevel == 2 || now.Sub(last) > deskAwayType || in.failed.Load() {
		a.deskFree()
		if in.failed.Load() {
			a.notify("The virtual keyboard stopped working. Close the desktop and start it again", true)
		}
		return
	}
	if last.After(a.lastKey) {
		a.lastKey = last
		if a.dimLevel == 1 {
			a.wake()
		}
	}
}

// canInterrupt: a question won't get in the way of typing, a video, a transfer, another
// question, or the lock screen. The desktop's controls count unless the keys are the desktop's.
func (a *App) canInterrupt() bool {
	if _, ok := a.top().(*DeskView); ok {
		return a.desk.in.now() == deskOff && a.busy() == "" && a.dimLevel < 2
	}
	return a.dimLevel < 2 && a.canAskCar()
}

// ---- the question ----

// DeskAsk asks whether to start the desktop. Left alone it goes away after a minute.
type DeskAsk struct{ until time.Time }

func (v *DeskAsk) Key(a *App, k cp0.Key) {
	switch {
	case k.Name == "ENTER" || k.Slot() == 0:
		a.pop()
		a.snd.Play("select")
		a.startDesktop()
	case k.Back() || k.Slot() == 4:
		a.pop()
		a.snd.Play("back")
		a.notify("Open Desktop on the home screen to start it later", false)
	}
}

func (v *DeskAsk) Bar(a *App) []BarItem {
	return []BarItem{{"YES", artOK, false}, {}, {}, {}, {"NO", artNo, false}}
}

func (v *DeskAsk) Animating(a *App) bool {
	if !time.Now().Before(v.until) && a.top() == View(v) {
		a.pop()
	}
	return false
}

func (v *DeskAsk) Draw(a *App) {
	g, _, y, _, _ := linkBox(a, v, 92)
	g.textC(W/2, y+9, "DISPLAY DETECTED", cPictoEnter, 1, false)
	g.textC(W/2, y+29, "Start desktop mode?", cWhite, 1, true)
	grey := hex(0xb0b0b0)
	g.textC(W/2, y+48, "The desktop opens on your display.", grey, 1, false)
	g.textC(W/2, y+61, "Duo stays here.", grey, 1, false)
}

// ---- the controls ----

// DeskView is Duo's side while the desktop runs. Closing it leaves the desktop running.
type DeskView struct{}

func (v *DeskView) Key(a *App, k cp0.Key) {
	in := a.desk.in
	control := func(m deskInputMode) {
		if in == nil {
			alert(a, "CAN'T CONTROL IT FROM HERE", "The virtual keyboard couldn't be made ("+a.desk.inErr+
				"). Use a USB mouse and keyboard, or close the desktop and start it again.")
			return
		}
		a.snd.Play("select")
		in.set(m)
	}
	switch {
	case k.Slot() == 0 || k.Name == "ENTER":
		control(deskMouse)
	case k.Slot() == 1:
		control(deskType)
	case k.Slot() == 3:
		a.stopDesktop()
	case k.Slot() == 4 || k.Back(): // 8 goes back, as everywhere in Duo: one press too many is safe
		a.snd.Play("back")
		a.pop()
		a.notify("The desktop stays open. Open Desktop to get back here", false)
	}
}

// (the key bar shows their SVG renders, icons/{down,mouse,keyboard}.svg)
var artMouse = []string{
	"...#####...",
	"..#..#..#..",
	"..#..#..#..",
	"..#######..",
	"..#.....#..",
	"..#.....#..",
	"..#.....#..",
	"...#####...",
}

var artKeyboard = []string{
	"###########",
	"#.#.#.#.#.#",
	"#.........#",
	"#.#.#.#.#.#",
	"#.........#",
	"#..#####..#",
	"###########",
}

var artDown = []string{
	"...........",
	"....###....",
	"....###....",
	"....###....",
	"....###....",
	"..#######..",
	"...#####...",
	"....###....",
	".....#.....",
	"...........",
	"...........",
}

func (v *DeskView) Bar(a *App) []BarItem {
	switch a.desk.in.now() {
	case deskMouse:
		return []BarItem{{"CLICK", artOK, false}, {"RIGHT CLICK", artMouse, false}, {"UP", artUp, false},
			{"DOWN", artDown, false}, {"DONE", artBack, false}}
	case deskType:
		return nil // 4-8 type on the desktop
	}
	off := a.desk.in == nil
	return []BarItem{{"MOUSE", artMouse, off}, {"KEYBOARD", artKeyboard, off}, {}, {"CLOSE", artPower, false}, {"HIDE", artBack, false}}
}

func (v *DeskView) Animating(a *App) bool { return false }

func (v *DeskView) Draw(a *App) {
	g, d := a.g, &a.desk
	mode := d.in.now()
	pageTitle(a, map[deskInputMode]string{deskOff: "DESKTOP", deskMouse: "DESKTOP: MOUSE", deskType: "DESKTOP: KEYBOARD"}[mode], artScreen)
	x, y, w, h := 6, docTextTop, W-12, docTextHeight
	g.dsDetails(x, y, w, h)
	tx := x + 8
	warn := hex(0xdb2020)
	if curTheme.Dark {
		warn = hex(0xff8080)
	}
	caps := func(cy int, text string, keys ...string) {
		cx := tx
		for _, k := range keys {
			kw := textW(k, 1, false) + 8
			g.dsButton(cx, cy, kw, 14, cButton, false)
			g.text(cx+4, cy+3, k, cText, 1, false)
			cx += kw + 3
		}
		g.text(cx+5, cy+3, text, cText, 1, false)
	}
	if !d.plugged && mode != deskOff {
		g.textR(x+w-8, y+h-14, "HDMI is unplugged", warn, 1, false)
	}
	switch mode {
	case deskMouse:
		g.text(tx, y+6, "These keys move the pointer on your display:", cSub, 1, false)
		caps(y+22, "Move (hold to go faster)", "F", "X", "Z", "C")
		caps(y+40, "Click (hold to drag)", "4", "ENTER")
		caps(y+58, "Type with the keyboard", "TAB")
		caps(y+76, "Back to Duo", "8", "ESC")
		return
	case deskType:
		g.text(tx, y+6, "Type: it goes to your display.", cText, 1, true)
		caps(y+26, "Use the mouse", "HOLD ESC")
		g.text(tx, y+50, "A quick press on Esc is Esc on the desktop.", cSub, 1, false)
		g.text(tx, y+64, "Volume and brightness keys still work here.", cSub, 1, false)
		keycaps(a, "HOLD ESC", "Mouse")
		return
	}

	line := "On your display for " + deskTime(time.Since(d.since))
	ink := cText
	if !d.plugged {
		line, ink = "HDMI is unplugged. Your work is still open.", warn
	}
	g.text(tx, y+6, line, ink, 1, true)

	// memory
	free := d.free
	ink = cText
	if free >= 0 && free < deskLow {
		ink = warn
	}
	g.text(tx, y+26, "Memory", cText, 1, false)
	bx, bw := tx+56, 120
	g.frame(bx-1, y+26, bw+2, 11, cBorder)
	g.rect(bx, y+27, bw, 9, cGridBG)
	if free > 0 {
		c := a.theme()
		if free < deskLow {
			c = warn
		}
		g.rect(bx, y+27, min(bw, bw*free/240), 9, c)
	}
	if free >= 0 {
		g.text(bx+bw+8, y+26, fmt.Sprintf("%d MB free", free), ink, 1, false)
	}

	st := a.status.snapshot()
	bat := "unknown"
	if st.Battery >= 0 {
		bat = fmt.Sprintf("%d%%", st.Battery)
		if st.Charging {
			bat += ", charging"
		}
	}
	g.text(tx, y+44, "Battery", cText, 1, false)
	g.text(bx-1, y+44, bat, cText, 1, false)

	g.text(tx, y+62, "USB", cText, 1, false)
	usb := "Off. Slide the USB switch to the right."
	switch {
	case d.usb.mouse && d.usb.keyboard:
		usb = "Mouse and keyboard found"
	case d.usb.mouse:
		usb = "Mouse found"
	case d.usb.keyboard:
		usb = "Keyboard found"
	case d.usb.host:
		usb = "On. Plug in a mouse or keyboard."
	}
	g.text(bx-1, y+62, usb, cText, 1, false)
	tip := "No mouse? Press 4 to use these keys as one."
	if d.in == nil {
		tip = "Use a USB mouse and keyboard."
	} else if free >= 0 && free < deskLow {
		tip = "Close something on the desktop to free memory."
	}
	g.text(tx, y+h-16, tip, cSub, 1, false)
}

func deskTime(t time.Duration) string {
	m := int(t.Minutes())
	switch {
	case m < 1:
		return "less than a minute"
	case m < 60:
		return count(m, "minute", "minutes")
	}
	return fmt.Sprintf("%d:%02d hours", m/60, m%60)
}

// ---- Settings > Desktop ----

func desktopPage(a *App) View {
	l := page("DESKTOP", artScreen)
	l.Refresh = func(a *App, l *RowList) {
		if !deskHost.available() {
			l.Rows = []*Row{{Label: "Desktop mode", Value: "NOT AVAILABLE"}}
			l.Footer = "Needs an HDMI port and the Raspberry Pi desktop"
			return
		}
		start := &Row{Label: "Start desktop mode", Kind: rowAction, Do: func(a *App, r *Row) { a.startDesktop() }}
		if a.desk.running {
			start = &Row{Label: "Desktop controls", Kind: rowLink, Value: "RUNNING", Do: func(a *App, r *Row) { a.showDesk() }}
		}
		setup := &Row{Label: "Setup", Value: "DONE"}
		if c := desktopCheck(); c.State != docOK {
			setup = &Row{Label: "Set up", Kind: rowLink, Value: strings.ToUpper(c.Detail), Do: func(a *App, r *Row) {
				a.deskSetup(func() {
					a.notify("Desktop mode is ready", false)
					l.Refresh(a, l)
				})
			}}
		}
		screen := "NOT PLUGGED IN"
		if deskHost.plugged() {
			screen = "FOUND"
		}
		l.Rows = []*Row{start,
			{Label: "HDMI display", Value: screen},
			{Label: "Ask when one is plugged in", Kind: rowToggle, On: a.cfg.DeskAsk, Do: func(a *App, r *Row) { a.cfg.DeskAsk = r.On; a.save() }},
			{Label: "Picture size", Kind: rowChoice, Choices: []string{"720P (FASTER)", "1080P"}, Choice: btoi(a.cfg.DeskMode == deskModes[1]),
				Do: func(a *App, r *Row) {
					a.cfg.DeskMode = deskModes[r.Choice]
					a.save()
					if a.desk.running {
						a.notify("From the next time the desktop starts", false)
					}
				}},
			setup,
			{Label: "How it works", Kind: rowLink, Do: func(a *App, r *Row) { a.push(&DocText{title: "DESKTOP MODE", art: artScreen, paras: deskHelp()}) }},
		}
		l.Footer = "A full desktop on a TV or monitor"
	}
	l.Refresh(a, l)
	return l
}

func deskHelp() []string {
	return []string{
		"Desktop mode shows the Raspberry Pi desktop on a TV or monitor, while Duo stays on this screen.",
		"", "To use it:",
		"1. Plug the display into HDMI, turn it on and choose its HDMI input.",
		"2. Choose Yes when Duo asks, or open Desktop on the home screen.",
		"3. For a USB mouse, keyboard or dongle, slide the USB switch to the right and use the USB-A port. With the switch on the left, USB connects to a computer instead.",
		"", "Without a mouse or keyboard:",
		"- Press 4 on the desktop's screen here: F X Z C move the pointer, 4 clicks, 5 right-clicks, 6 and 7 scroll.",
		"- Press Tab to type, and hold Esc to go back to the mouse.",
		"", "Memory:",
		"The Cardputer has little memory for a desktop. Open one or two light programs at a time. Web browsers are slow, and big pages may not open. If it runs out, Linux closes something on the desktop before Duo.",
		"", "Closing it:",
		"Save your work, then press 7 on the desktop's screen here. 8 only hides that screen: the desktop stays open. If the cable comes out, the desktop stays open with your work.",
		"", "Good to know:",
		"- Charging: use the USB-C port on the right. It works with the switch on either side.",
		"- Locking Duo doesn't lock the desktop.",
		"- Wi-Fi stays on while the desktop is open.",
	}
}
