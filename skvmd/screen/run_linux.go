// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"fmt"
	"image"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"skvmd/frontpin"
	"skvmd/settings"
)

// Screen runs the front display: the boot screen until skvmd serves and the
// clock is set, then the date and time; the backlight follows the setting's
// level and dimming periods. Touching it can open the picker (picker.go).
type Screen struct {
	poke   chan struct{}
	ready  atomic.Bool
	prompt atomic.Value // string: a change waiting for the reset button
	log    *log.Logger

	ctlPath  string // the controller driver's status, "" if none
	ctlWoken bool   // the display was restarted to start the controller
	mu       sync.Mutex
	ctl      *Controller // last read

	touches chan touch // nil without touch input or a port switch
	picks   chan pick  // the last choice, for WaitPick
	names   []string   // the computers' names (under mu)
	pin     *frontpin.Store
	event   func(name, detail string) // for the audit log
	waiting chan struct{}             // closed when another WaitPick takes over (under mu)
}

// pick is a computer chosen on the picker.
type pick struct {
	port int
	at   time.Time
}

// pickValid: a choice skvmd didn't take in this time doesn't count any
// more, so nothing switches long after someone touched the screen.
const pickValid = 3 * time.Second

// clockValid: before the clock is set (no RTC; NTP not synced yet) the time
// reads 1970.
func clockValid(t time.Time) bool { return t.Year() >= 2025 }

// Start opens the display and starts drawing; nil if there is no display.
func Start(logger *log.Logger, pin *frontpin.Store, event func(name, detail string)) *Screen {
	if !settings.ScreenPresent() {
		return nil
	}
	d, err := Open()
	if err != nil {
		logger.Printf("front display: %v", err)
		return nil
	}
	var in io.ReadCloser
	if sw, _ := settings.Switch(); sw.Present {
		if in, err = openTouch(); err != nil {
			logger.Printf("front display: %v", err)
		}
	}
	return start(d, in, logger, pin, event)
}

// panel is the display (drm_linux.go).
type panel interface {
	Show(*image.RGBA) error
	Shown() bool
	Restart() error
}

// start runs the display d; in is its touch input, nil for none.
func start(d panel, in io.ReadCloser, logger *log.Logger, pin *frontpin.Store, event func(name, detail string)) *Screen {
	s := &Screen{pin: pin, event: event, poke: make(chan struct{}, 1), log: logger, ctlPath: findController(), picks: make(chan pick, 1)}
	s.prompt.Store("")
	if in != nil {
		s.touches = make(chan touch)
		go func() {
			err := readTouches(in, time.Now, func(t touch) { s.touches <- t })
			logger.Printf("front display: touch: %v", err)
			in.Close()
		}()
	}
	go s.run(d)
	return s
}

// Refresh redraws now (after a setting changed).
func (s *Screen) Refresh() {
	if s == nil {
		return
	}
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

// Prompt shows a change waiting for the reset button ("" for none): the
// owner checks on the device itself what the press will confirm.
func (s *Screen) Prompt(summary string) {
	if s == nil {
		return
	}
	s.prompt.Store(summary)
	s.Refresh()
}

// Touch reports whether the display can be used to choose a computer.
func (s *Screen) Touch() bool { return s != nil && s.touches != nil }

// SetNames sets the names the picker shows, one per port.
func (s *Screen) SetNames(names []string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.names = append([]string(nil), names...)
	s.mu.Unlock()
	s.Refresh()
}

// name is a port's name, "" if it has none.
func (s *Screen) name(port int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if port < 1 || port > len(s.names) {
		return ""
	}
	return s.names[port-1]
}

// WaitPick waits for someone to choose a computer on the display and
// returns its port, or 0 when timeout passes or a newer call takes over.
// The display only asks: skvmd stops what it is typing and then switches,
// as it does for the web page.
func (s *Screen) WaitPick(timeout time.Duration) int {
	me := make(chan struct{})
	s.mu.Lock()
	if s.waiting != nil {
		close(s.waiting)
	}
	s.waiting = me
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.waiting == me {
			s.waiting = nil
		}
		s.mu.Unlock()
	}()
	end := time.After(timeout)
	for {
		select {
		case p := <-s.picks:
			if time.Since(p.at) < pickValid {
				return p.port
			}
		case <-me:
			return 0
		case <-end:
			return 0
		}
	}
}

// choose hands a choice to WaitPick, in place of one not taken yet.
func (s *Screen) choose(port int, now time.Time) {
	select {
	case <-s.picks:
	default:
	}
	s.picks <- pick{port, now} // only run sends, so there is room
}

// Ready switches from the boot screen to the clock once it is set.
func (s *Screen) Ready() {
	if s == nil {
		return
	}
	s.ready.Store(true)
	s.Refresh()
}

// Controller is the screen controller's keep-alive status; nil when the
// device has none.
func (s *Screen) Controller() *Controller {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ctl
}

// controllerCheckEvery: how soon the display restarts after the driver
// has reset the controller.
const controllerCheckEvery = 2 * time.Second

// checkController reads the driver's status. When the driver has reset the
// controller since the last read, the display pipeline is restarted too
// (the panel's init sequence again), in case the controller's reset did
// not bring the picture back by itself; it returns true then.
func (s *Screen) checkController(d panel) bool {
	if s.ctlPath == "" {
		return false
	}
	raw, err := os.ReadFile(s.ctlPath)
	if err != nil {
		return false
	}
	c := parseController(string(raw), time.Now(), uptime())
	s.mu.Lock()
	prev := s.ctl
	s.ctl = &c
	s.mu.Unlock()
	if !d.Shown() {
		return false
	}
	// The controller's touch side (and with it the keep-alive) only runs
	// once the kernel has set the panel up; at boot the panel still runs
	// U-Boot's setup, so restart the display once.
	if c.State == "starting" && !s.ctlWoken {
		s.ctlWoken = true
		s.log.Printf("front display: starting the screen controller's keep-alive")
		if err := d.Restart(); err != nil {
			s.log.Printf("front display: %v", err)
		}
		return true
	}
	if prev == nil || c.Repairs <= prev.Repairs {
		return false
	}
	s.log.Printf("front display: the controller was reset (%s); restarting the display", c.LastReason)
	if err := d.Restart(); err != nil {
		s.log.Printf("front display: %v", err)
	}
	return true
}

func findController() string {
	m, _ := filepath.Glob("/sys/bus/i2c/drivers/axs15205/*/status")
	if len(m) == 0 {
		return ""
	}
	return m[0]
}

func uptime() time.Duration {
	raw, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0
	}
	f, _, _ := strings.Cut(string(raw), " ")
	sec, err := strconv.ParseFloat(f, 64)
	if err != nil {
		return 0
	}
	return time.Duration(sec * float64(time.Second))
}

func (s *Screen) run(d panel) {
	var (
		lastText  string
		lastLevel = -1
		bl        = findBacklight()
		failed    bool
		pk        picker
		kp        keypad
		pinSeen   = s.pin.Changes()
		moving    pick      // the choice skvmd is switching to
		used      time.Time // the last touch since the right PIN
	)
	for {
		if s.checkController(d) {
			lastLevel = -1 // set the backlight again
		}
		cfg := settings.Screen()
		now := time.Now().In(settings.Location())
		var (
			text string
			draw func() error
		)
		prompt := s.prompt.Load().(string)
		var sw settings.SwitchState
		if n := s.pin.Changes(); n != pinSeen { // set or removed: start again
			pinSeen, used = n, time.Time{}
			pk.close()
			kp.close()
		}
		kp.expire(time.Now())
		if pk.expire(time.Now()); prompt != "" || !cfg.TouchSwitch || !s.ready.Load() {
			pk.close()
			kp.close()
			moving, used = pick{}, time.Time{}
		} else if pk.open || moving.port != 0 {
			sw, _ = settings.Switch()
			if moving.port != 0 && sw.Port == moving.port { // done: show it
				moving = pick{}
				pk.result(time.Now(), s.pin.Enabled())
			} else if moving.port != 0 && time.Since(moving.at) > pickGiveUp {
				s.log.Printf("front display: computer %d was chosen but not switched to", moving.port)
				moving = pick{}
				pk.result(time.Now(), s.pin.Enabled())
			}
		}
		var locked time.Duration
		if kp.open {
			locked = s.pin.Wait()
		}
		switch {
		case prompt != "":
			text = "confirm\n" + prompt
			draw = func() error { return d.Show(ToPanel(Confirm(prompt))) }
		case !s.ready.Load():
			text = "boot"
			draw = func() error { return d.Show(ToPanel(Splash("Starting…"))) }
		case moving.port != 0:
			name := s.name(moving.port)
			if name == "" {
				name = "computer " + strconv.Itoa(moving.port)
			}
			text = "moving\n" + name
			draw = func() error { return d.Show(ToPanel(Moving(name))) }
		case pk.open && sw.Present:
			ports := make([]Port, len(sw.Ports))
			for i, p := range sw.Ports {
				ports[i] = Port{Name: s.name(p.Port), Selected: p.Port == sw.Port, HDMI: p.HDMI, USB: p.USB}
			}
			text = fmt.Sprintf("picker\n%+v", ports)
			draw = func() error { return d.Show(ToPanel(Picker(ports))) }
		case kp.open && locked > 0:
			text = "locked\n" + (locked + time.Second - 1).Truncate(time.Second).String()
			draw = func() error { return d.Show(ToPanel(Locked(locked))) }
		case kp.open:
			kp.mix(cfg.ScramblePIN)
			order, n, wrong, key := kp.order, len(kp.digits), kp.wrong, kp.pressed()
			text = fmt.Sprintf("keypad\n%s %d %v %d", order, n, wrong, key)
			draw = func() error { return d.Show(ToPanel(Keypad(order, n, wrong, key))) }
		case !clockValid(now):
			text = "noclock"
			draw = func() error { return d.Show(ToPanel(Splash("Waiting for the time"))) }
		default:
			c, dt := cfg.Texts(now)
			text = c + "\n" + dt
			draw = func() error { return d.Show(ToPanel(Clock(c, dt))) }
		}
		if text != lastText {
			if err := draw(); err != nil {
				if !failed {
					s.log.Printf("front display: %v", err)
				}
				failed = true
			} else {
				failed = false
				lastText = text
			}
		}
		level := cfg.Brightness
		if clockValid(now) && prompt == "" {
			level = cfg.LevelAt(now)
		}
		if (prompt != "" || pk.open || kp.open || moving.port != 0) && level < 50 { // readable even while dimmed or off
			level = 50
		}
		if level != lastLevel && bl.set(level) == nil {
			lastLevel = level
		}
		// Wake at the next second or minute, or when poked.
		step := time.Minute
		if cfg.Seconds() || !s.ready.Load() || !clockValid(now) {
			step = time.Second
		}
		wait := now.Truncate(step).Add(step).Sub(time.Now().In(now.Location())) + 5*time.Millisecond
		if s.ctlPath != "" && wait > controllerCheckEvery {
			wait = controllerCheckEvery
		}
		if pk.open {
			wait = min(wait, max(time.Until(pk.until), 0))
		}
		if kp.open {
			wait = min(wait, max(time.Until(kp.until), 0))
			if locked > 0 {
				wait = min(wait, time.Second)
			}
		}
		if moving.port != 0 {
			wait = 100 * time.Millisecond
		}
		timer := time.NewTimer(wait)
		for again := false; !again; {
			select {
			case <-s.poke:
				again = true
			case <-timer.C:
				again = true
			case t := <-s.touches:
				if !cfg.TouchSwitch || !s.ready.Load() || moving.port != 0 || s.prompt.Load().(string) != "" {
					pk, kp = picker{last: t.at}, keypad{last: t.at}
					continue
				}
				keep := time.Duration(cfg.PickerSeconds) * time.Second
				unlocked := t.at.Sub(used) < time.Duration(cfg.PINSeconds)*time.Second
				if (!pk.open || pk.show) && s.pin.Enabled() && !unlocked {
					before := kp
					if pk.show {
						pk.close()
					}
					if s.pin.Wait() > 0 {
						// Nothing to type now; a touch shows how long.
						kp = keypad{open: true, until: t.at.Add(keypadTime), last: t.at}
					} else if kp.touch(t) && s.unlock(&kp) {
						used = time.Now()
						pk = picker{open: true, until: used.Add(keep), last: used}
					}
					again = kp.open != before.open || kp.digits != before.digits ||
						kp.wrong != before.wrong || kp.pressed() != before.pressed()
					continue
				}
				if unlocked {
					used = t.at
				}
				wasOpen := pk.open
				if port := pk.touch(t, keep); port != 0 {
					pk.close()
					if cur, err := settings.Switch(); err == nil && cur.Port != port {
						moving = pick{port, t.at}
						s.choose(port, t.at)
					}
				}
				again = pk.open != wasOpen
			}
		}
		timer.Stop()
	}
}

// unlock tries the PIN on the number pad, and closes it if it is right.
func (s *Screen) unlock(kp *keypad) bool {
	ok, wrong := s.pin.Check(kp.digits)
	kp.digits, kp.order = "", ""
	if ok {
		kp.close()
		return true
	}
	kp.wrong = true
	detail := fmt.Sprintf("%d in a row", wrong)
	if w := s.pin.Wait(); w > 0 {
		detail += ", locked for " + w.Round(time.Second).String()
	}
	s.event("front_pin_wrong", detail)
	return false
}

const pickGiveUp = 10 * time.Second // a switch takes a second or two

type backlight struct {
	path string
	max  int
}

func findBacklight() backlight {
	m, _ := filepath.Glob("/sys/class/backlight/*/max_brightness")
	if len(m) == 0 {
		return backlight{}
	}
	b, err := os.ReadFile(m[0])
	if err != nil {
		return backlight{}
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	return backlight{path: filepath.Join(filepath.Dir(m[0]), "brightness"), max: n}
}

// set the backlight to pct percent (0 = off; otherwise at least the lowest
// visible step).
func (b backlight) set(pct int) error {
	if b.path == "" || b.max <= 0 {
		return nil
	}
	v := 0
	if pct > 0 {
		v = max(1, (b.max*pct+50)/100)
	}
	return os.WriteFile(b.path, []byte(strconv.Itoa(v)), 0)
}
