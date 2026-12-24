// SPDX-License-Identifier: GPL-2.0-only

package screen

import "time"

// Choosing a computer on the front display. The first touch only opens the
// picker, a page with a box for each port; a second, separate tap on a box
// chooses it. A brush against the screen, a finger that stays on it, a
// slide or a report the controller made up doesn't switch anything.
const (
	pickerTime  = 8 * time.Second        // closes this long after the last touch
	pickerGap   = 400 * time.Millisecond // finger off the screen before a tap counts
	pickerPress = 2 * time.Second        // a longer press is not a tap
	pickDone    = 2 * time.Second        // stays to show the new choice
)

// touch is a report from the panel, in page pixels. lost: reports are
// missing, so whatever was going on doesn't count.
type touch struct {
	down, lost bool
	x, y       int
	at         time.Time
}

type picker struct {
	open  bool
	until time.Time
	show  bool // only shows what was chosen: with a PIN set, a tap needs it again

	down  bool // a finger is on the screen
	armed bool // and lifting it chooses box
	box   int
	since time.Time
	last  time.Time // last report
}

// touch handles a report and returns the chosen port, 0 for none.
func (p *picker) touch(t touch) int {
	quiet := t.at.Sub(p.last) >= pickerGap
	p.last = t.at
	switch {
	case t.lost:
		p.down, p.armed = false, false
	case t.down && p.down: // still on the screen, perhaps moved
		if boxAt(t.x, t.y) != p.box {
			p.armed = false
		}
	case t.down:
		p.down, p.since, p.box = true, t.at, boxAt(t.x, t.y)
		p.armed = p.open && quiet && p.box != 0
		p.open, p.until = true, t.at.Add(pickerTime)
	default:
		chosen := p.down && p.armed && t.at.Sub(p.since) <= pickerPress
		p.down, p.armed = false, false
		if chosen {
			return p.box
		}
	}
	return 0
}

// expire closes the picker when its time is up.
func (p *picker) expire(now time.Time) {
	if p.open && !now.Before(p.until) {
		p.close()
	}
}

// close also makes a finger that is on the screen now count for nothing.
func (p *picker) close() { p.open, p.show, p.armed = false, false, false }

// result shows the choice for a moment.
func (p *picker) result(now time.Time, pin bool) {
	p.open, p.show, p.until = true, pin, now.Add(pickDone)
}

// Boxes on the page, one per port.
const (
	boxes   = 4
	boxGap  = 8
	boxW    = (Width - (boxes+1)*boxGap) / boxes
	boxTop  = 6
	boxH    = Height - 2*boxTop
	boxStep = boxW + boxGap
)

// boxAt is the port whose box is at a page position, 0 for none.
func boxAt(x, y int) int {
	x -= boxGap
	if x < 0 || x/boxStep >= boxes || x%boxStep >= boxW || y < 0 || y >= Height {
		return 0
	}
	return x/boxStep + 1
}

// FromPanel turns a panel position into a page position (ToPanel's inverse).
func FromPanel(px, py int) (x, y int) { return py, PanelW - 1 - px }
