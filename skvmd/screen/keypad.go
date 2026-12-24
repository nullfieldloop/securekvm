// SPDX-License-Identifier: GPL-2.0-only

package screen

import (
	"crypto/rand"
	"math/big"
	"time"

	"skvmd/frontpin"
)

// The number pad: with a PIN set, the first touch shows it instead of the
// picker, and the right PIN opens the picker. When the picker closes, the
// PIN is needed again.
const (
	keypadTime = 15 * time.Second // closes this long after the last touch
	// A finger that seems to leave and come back sooner is still the same
	// press, so one press never gives two digits.
	keypadGap = 60 * time.Millisecond
)

// Keys, by position: two rows on the right of the page.
const (
	keyDelete = 'D'
	keyEnter  = 'E'

	keyCols = 6
	keyRows = 2
	keyX    = 162
	keyY    = 4
	keyStep = 80
	keyRow  = 84
	keyW    = keyStep - 6
	keyH    = keyRow - 6
)

// inOrder is the usual order of the digits, read along the rows.
const inOrder = "1234567890"

// scrambled is a random order. Someone who sees where a finger goes, or the
// marks it leaves, doesn't learn the PIN from that.
func scrambled() string {
	d := []byte(inOrder)
	for i := len(d) - 1; i > 0; i-- {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			panic(err) // crypto/rand never fails
		}
		j := int(n.Int64())
		d[i], d[j] = d[j], d[i]
	}
	return string(d)
}

// keyIn is the key in a row and column for an order of the digits, 0 for
// none.
func keyIn(order string, row, col int) byte {
	i := row*(keyCols-1) + col
	switch {
	case col == keyCols-1 && row == 0:
		return keyDelete
	case col == keyCols-1:
		return keyEnter
	case i < len(order):
		return order[i]
	}
	return 0
}

// keyAt is the key at a page position, 0 for none.
func keyAt(order string, x, y int) byte {
	x, y = x-keyX, y-keyY
	if x < 0 || y < 0 || x/keyStep >= keyCols || y/keyRow >= keyRows || x%keyStep >= keyW || y%keyRow >= keyH {
		return 0
	}
	return keyIn(order, y/keyRow, x/keyStep)
}

type keypad struct {
	open   bool
	until  time.Time
	digits string
	wrong  bool   // the last PIN was wrong
	order  string // of the digits; "" until mix

	down, armed bool
	key         byte
	last        time.Time
}

// touch handles a report. enter: the PIN in digits is complete.
func (k *keypad) touch(t touch) (enter bool) {
	quiet := t.at.Sub(k.last) >= keypadGap
	k.last = t.at
	switch {
	case t.lost:
		k.down, k.armed = false, false
	case t.down && k.down:
		if keyAt(k.order, t.x, t.y) != k.key {
			k.armed = false
		}
	case t.down:
		k.down, k.key = true, keyAt(k.order, t.x, t.y)
		k.armed = k.open && quiet && k.key != 0
		k.open, k.until = true, t.at.Add(keypadTime)
	default:
		press := k.down && k.armed
		k.down, k.armed = false, false
		if !press {
			return false
		}
		switch k.key {
		case keyEnter:
			return len(k.digits) >= frontpin.MinDigits
		case keyDelete:
			if n := len(k.digits); n > 0 {
				k.digits = k.digits[:n-1]
			}
		default:
			if len(k.digits) < frontpin.MaxDigits {
				k.digits += string(k.key)
				k.wrong = false
			}
		}
	}
	return false
}

func (k *keypad) expire(now time.Time) {
	if k.open && !now.Before(k.until) {
		k.close()
	}
}

func (k *keypad) close() { k.open, k.armed, k.wrong, k.digits, k.order = false, false, false, "", "" }

// mix chooses the order of the digits, once for each time the pad opens and
// for each PIN tried. Until then no digit can be pressed.
func (k *keypad) mix(scramble bool) {
	switch {
	case k.order != "":
	case scramble:
		k.order = scrambled()
	default:
		k.order = inOrder
	}
}

// pressed is the key to show as pressed, 0 for none.
func (k *keypad) pressed() byte {
	if k.armed {
		return k.key
	}
	return 0
}
