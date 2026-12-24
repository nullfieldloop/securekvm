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
func at(order string, key byte) (x, y int) {
	for r := range keyRows {
		for c := range keyCols {
			if keyIn(order, r, c) == key {
				return keyX + c*keyStep + keyW/2, keyY + r*keyRow + keyH/2
			}
		}
	}
	return 10, 10 // no key there
}

type typist struct {
	k   keypad
	now time.Time

	scramble bool
}

func (p *typist) report(down bool, key byte, after time.Duration) bool {
	p.now = p.now.Add(after)
	x, y := at(p.k.order, key)
	enter := p.k.touch(touch{down: down, x: x, y: y, at: p.now})
	p.k.mix(p.scramble)
	return enter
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

func TestScramble(t *testing.T) {
	// Each digit lands on each place about equally often.
	const rounds = 5000
	var n [10][10]int
	for range rounds {
		o := scrambled()
		if len(o) != 10 {
			t.Fatalf("order %q", o)
		}
		for i := range 10 {
			n[o[i]-'0'][i]++
		}
	}
	for d := range n {
		sum := 0
		for i, c := range n[d] {
			if sum += c; c < rounds/10*7/10 || c > rounds/10*13/10 {
				t.Errorf("digit %d on place %d: %d times", d, i, c)
			}
		}
		if sum != rounds { // missing from an order, or in it twice
			t.Errorf("digit %d: %d times in %d orders", d, sum, rounds)
		}
	}

	p := typist{now: t0, scramble: true}
	orders := map[string]bool{}
	for range 5 {
		p.press("5")
		o := p.k.order
		if !p.press("2580E") || p.k.digits != "2580" {
			t.Fatalf("digits %q", p.k.digits)
		}
		if p.k.order != o {
			t.Fatal("the order changed while typing")
		}
		orders[o] = true
		p.k.close()
		p.now = p.now.Add(time.Second)
	}
	if len(orders) < 4 {
		t.Fatalf("only %d orders in 5 openings", len(orders))
	}
	// Without an order yet, no digit can be pressed.
	k := keypad{open: true, until: t0.Add(time.Hour)}
	x, y := at(inOrder, '5')
	k.touch(touch{down: true, x: x, y: y, at: t0.Add(time.Second)})
	if k.touch(touch{x: x, y: y, at: t0.Add(1100 * time.Millisecond)}); k.digits != "" {
		t.Fatal("a digit nobody could see")
	}
}

func TestKeypadPage(t *testing.T) {
	seen := map[byte]int{}
	for y := range Height {
		for x := range Width {
			seen[keyAt(inOrder, x, y)]++
		}
	}
	for _, k := range []byte("0123456789DE") {
		if seen[k] != keyW*keyH {
			t.Errorf("key %c has %d pixels, want %d", k, seen[k], keyW*keyH)
		}
	}
	if keyAt(inOrder, -1, -1) != 0 || keyAt(inOrder, Width, Height) != 0 || keyAt(inOrder, 5000, 20) != 0 {
		t.Error("a key outside the page")
	}
	dir := os.Getenv("SKVM_SCREEN_DUMP")
	for name, img := range map[string]*image.RGBA{
		"pin":     Keypad(inOrder, 3, false, '5'),
		"pinfull": Keypad("7304918562", 8, false, 0),
		"wrong":   Keypad(inOrder, 0, true, 0),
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
