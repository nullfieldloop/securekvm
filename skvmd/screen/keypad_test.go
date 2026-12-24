// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// at is the middle of a key.
func at(key byte) (x, y int) {
	for r := range keys {
		for c, k := range keys[r] {
			if k == key {
				return keyX + c*keyStep + keyW/2, keyY + r*keyRow + keyH/2
			}
		}
	}
	return 10, 10 // no key there
}

type typist struct {
	k   keypad
	now time.Time
}

func (p *typist) report(down bool, key byte, after time.Duration) bool {
	p.now = p.now.Add(after)
	x, y := at(key)
	return p.k.touch(touch{down: down, x: x, y: y, at: p.now})
}

func (p *typist) press(s string) (enter bool) {
	for i := range len(s) {
		p.report(true, s[i], 100*time.Millisecond)
		enter = p.report(false, s[i], 50*time.Millisecond)
	}
	return enter
}

func TestKeypad(t *testing.T) {
	p := typist{now: t0}
	if p.press("5"); !p.k.open || p.k.digits != "" {
		t.Fatalf("the first touch only opens it: %+v", p.k)
	}
	if p.press("258E") || p.k.digits != "258" {
		t.Fatal("OK with too few digits")
	}
	if !p.press("0E") || p.k.digits != "2580" {
		t.Fatalf("digits %q", p.k.digits)
	}
	if p.press("DD13579113"); p.k.digits != "25135791" {
		t.Fatalf("digits %q, want 8 at most", p.k.digits)
	}
	p.press("DDDDDDDDD")
	if p.press("x"); p.k.digits != "" {
		t.Fatalf("digits %q after deleting all", p.k.digits)
	}

	// A held finger that flickers gives one digit.
	p.report(true, '7', time.Second)
	for range 5 {
		p.report(false, '7', 200*time.Millisecond)
		p.report(true, '7', 10*time.Millisecond)
	}
	if p.report(false, '7', 200*time.Millisecond); p.k.digits != "7" {
		t.Fatalf("digits %q from one press", p.k.digits)
	}
	// Sliding off a key cancels it, and so do lost reports.
	p.report(true, '1', time.Second)
	p.report(true, '2', 50*time.Millisecond)
	p.report(false, '2', 50*time.Millisecond)
	p.report(true, '1', time.Second)
	p.k.touch(touch{lost: true, at: p.now})
	if p.report(false, '1', 50*time.Millisecond); p.k.digits != "7" {
		t.Fatalf("digits %q after a slide", p.k.digits)
	}
	// Closing forgets the digits.
	if p.k.expire(p.now.Add(keypadTime + time.Second)); p.k.open || p.k.digits != "" {
		t.Fatalf("not closed: %+v", p.k)
	}
}

func TestKeypadPage(t *testing.T) {
	seen := map[byte]int{}
	for y := range Height {
		for x := range Width {
			seen[keyAt(x, y)]++
		}
	}
	for _, k := range []byte("0123456789DE") {
		if seen[k] != keyW*keyH {
			t.Errorf("key %c has %d pixels, want %d", k, seen[k], keyW*keyH)
		}
	}
	if keyAt(-1, -1) != 0 || keyAt(Width, Height) != 0 || keyAt(5000, 20) != 0 {
		t.Error("a key outside the page")
	}
	dir := os.Getenv("SKVM_SCREEN_DUMP")
	for name, img := range map[string]*image.RGBA{
		"pin":     Keypad(3, false, '5'),
		"pinfull": Keypad(8, false, 0),
		"wrong":   Keypad(0, true, 0),
		"locked":  Locked(time.Hour),
		"locked1": Locked(1500 * time.Millisecond),
	} {
		if ink := inkBox(img); ink.Max.X > Width-2 || ink.Min.X < 8 {
			t.Errorf("%s: drawn at %v", name, ink)
		}
		if dir != "" {
			f, _ := os.Create(filepath.Join(dir, name+".png"))
			png.Encode(f, img)
			f.Close()
		}
	}
}
