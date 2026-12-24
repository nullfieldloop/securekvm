// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

const keep = 8 * time.Second

// step is a report ms after the start; x < 0: the finger is up.
type step struct{ ms, x int }

func play(p *picker, steps ...step) (port, at int) {
	for i, s := range steps {
		t := touch{down: s.x >= 0, x: s.x, y: 80, at: t0.Add(time.Duration(s.ms) * time.Millisecond)}
		if got := p.touch(t, keep); got != 0 {
			return got, i
		}
	}
	return 0, -1
}

func TestPicker(t *testing.T) {
	const b1, b2, b4 = 80, 240, 560 // inside boxes 1, 2 and 4
	for name, c := range map[string]struct {
		steps []step
		port  int
	}{
		"touch, then a tap":              {[]step{{0, b1}, {80, -1}, {1000, b2}, {1090, -1}}, 2},
		"the last box":                   {[]step{{0, b1}, {80, -1}, {1000, b4}, {1090, -1}}, 4},
		"one touch only opens":           {[]step{{0, b2}, {80, -1}}, 0},
		"a long first touch":             {[]step{{0, b2}, {500, b2}, {3000, -1}}, 0},
		"second tap too soon":            {[]step{{0, b2}, {80, -1}, {300, b2}, {360, -1}}, 0},
		"a held finger that flickers":    {[]step{{0, b2}, {900, b2}, {905, -1}, {915, b2}, {1800, b2}, {1805, -1}, {1815, b2}}, 0},
		"a slide to another box":         {[]step{{0, b1}, {80, -1}, {1000, b1}, {1050, b2}, {1100, -1}}, 0},
		"a slide there and back":         {[]step{{0, b1}, {80, -1}, {1000, b1}, {1050, b2}, {1080, b1}, {1100, -1}}, 0},
		"between the boxes":              {[]step{{0, b1}, {80, -1}, {1000, 163}, {1090, -1}}, 0},
		"the second touch rests on it":   {[]step{{0, b1}, {80, -1}, {1000, b2}, {3500, -1}}, 0},
		"up without down":                {[]step{{0, -1}, {1000, -1}}, 0},
		"a third touch after a slow one": {[]step{{0, b1}, {80, -1}, {1000, b2}, {3500, -1}, {4000, b2}, {4100, -1}}, 2},
	} {
		if port, _ := play(&picker{}, c.steps...); port != c.port {
			t.Errorf("%s: port %d, want %d", name, port, c.port)
		}
	}

	// After the time is up, the next touch opens it again and no more.
	var p picker
	play(&p, step{0, b1}, step{80, -1})
	if p.expire(t0.Add(keep - time.Millisecond)); !p.open {
		t.Error("closed too soon")
	}
	if p.expire(t0.Add(keep)); p.open {
		t.Error("still open")
	}
	if port, _ := play(&p, step{9000, b2}, step{9080, -1}); port != 0 || !p.open {
		t.Errorf("reopening chose %d, open %v", port, p.open)
	}
	// Closed while a finger is on a box: lifting it chooses nothing.
	play(&p, step{10000, b2})
	p.close()
	if port, _ := play(&p, step{10080, -1}); port != 0 {
		t.Errorf("chose %d on a closed picker", port)
	}
	// Reports were lost while a finger was on a box.
	p = picker{}
	play(&p, step{0, b1}, step{80, -1}, step{1000, b2})
	p.touch(touch{lost: true, at: t0.Add(1010 * time.Millisecond)}, keep)
	if port, _ := play(&p, step{1080, -1}); port != 0 {
		t.Errorf("chose %d after losing reports", port)
	}
}

func TestBoxAt(t *testing.T) {
	seen := map[int]int{}
	for x := -5; x < Width+5; x++ {
		seen[boxAt(x, 80)]++
	}
	for b := 1; b <= boxes; b++ {
		if seen[b] != boxW {
			t.Errorf("box %d is %d wide, want %d", b, seen[b], boxW)
		}
	}
	if boxAt(80, -1) != 0 || boxAt(80, Height) != 0 {
		t.Error("a box outside the page")
	}
	// The panel position of a pixel leads back to it.
	src := image.NewRGBA(image.Rect(0, 0, Width, Height))
	src.Pix[src.PixOffset(500, 20)] = 255
	dst := ToPanel(src)
	for y := 0; y < PanelH; y++ {
		for x := 0; x < PanelW; x++ {
			if dst.Pix[dst.PixOffset(x, y)] == 255 {
				if gx, gy := FromPanel(x, y); gx != 500 || gy != 20 {
					t.Errorf("panel %d,%d is page %d,%d", x, y, gx, gy)
				}
			}
		}
	}
}

func event(typ, code uint16, val int32) []byte {
	b := make([]byte, eventSize)
	binary.NativeEndian.PutUint16(b[timeSize:], typ)
	binary.NativeEndian.PutUint16(b[timeSize+2:], code)
	binary.NativeEndian.PutUint32(b[timeSize+4:], uint32(val))
	return b
}

func TestReadTouches(t *testing.T) {
	syn := event(evSyn, synReport, 0)
	r, w := io.Pipe()
	go func() {
		for _, group := range [][][]byte{
			{syn}, // nothing on the screen
			{event(evAbs, absX, 91), event(evAbs, absY, 500), event(evKey, btnTouch, 1), syn},
			{event(evAbs, absY, 510), syn},
			{event(evKey, btnTouch, 0), syn},
			{event(evAbs, absX, 1), event(evKey, btnTouch, 1), syn, event(evSyn, synDropped, 0), syn},
			{event(evKey, btnTouch, 0), syn},
		} {
			w.Write(bytes.Join(group, nil))
		}
		w.Write([]byte{1, 2, 3})
	}()
	var got []touch
	err := readTouches(r, func() time.Time { return t0 }, func(t touch) { got = append(got, t) })
	want := []touch{{down: true, x: 500, y: 80, at: t0}, {down: true, x: 510, y: 80, at: t0}, {x: 510, y: 80, at: t0},
		{down: true, x: 510, y: 170, at: t0}, {lost: true, x: 510, y: 170, at: t0}}
	if !errors.Is(err, io.ErrUnexpectedEOF) || len(got) != len(want) {
		t.Fatalf("%v, %+v", err, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("report %d: %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestWaitPick(t *testing.T) {
	s := &Screen{picks: make(chan pick, 1)}
	s.choose(2, time.Now())
	s.choose(3, time.Now())
	if p := s.WaitPick(time.Second); p != 3 {
		t.Errorf("got %d, want the last choice", p)
	}
	s.choose(2, time.Now().Add(-pickValid))
	if p := s.WaitPick(20 * time.Millisecond); p != 0 {
		t.Errorf("an old choice counted: %d", p)
	}
	first := make(chan int)
	go func() { first <- s.WaitPick(10 * time.Second) }()
	for {
		s.mu.Lock()
		w := s.waiting
		s.mu.Unlock()
		if w != nil {
			break
		}
		time.Sleep(time.Millisecond)
	}
	second := make(chan int)
	go func() { second <- s.WaitPick(10 * time.Second) }()
	if p := <-first; p != 0 {
		t.Errorf("the older call got %d", p)
	}
	s.choose(4, time.Now())
	if p := <-second; p != 4 {
		t.Errorf("the newer call got %d", p)
	}
}

// After a switch the picker only shows the choice if there is a PIN.
func TestResult(t *testing.T) {
	var p picker
	for _, pin := range []bool{true, false} {
		p.result(t0, pin)
		if !p.open || p.show != pin {
			t.Errorf("pin %v: %+v", pin, p)
		}
		if p.expire(t0.Add(pickDone)); p.open || p.show {
			t.Errorf("pin %v: still there: %+v", pin, p)
		}
	}
}
