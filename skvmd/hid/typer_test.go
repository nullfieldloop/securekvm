// SPDX-License-Identifier: GPL-2.0-only

package hid

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func mustLayout(t *testing.T, id string) layout {
	t.Helper()
	l, ok := findLayout(id)
	if !ok {
		t.Fatalf("no layout %q", id)
	}
	return l
}

func TestTypeTextReports(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	n := 0
	if err := typeText(context.Background(), d, mustLayout(t, "us"), "aA!\n", 0, func(i int) { n = i }); err != nil {
		t.Fatal(err)
	}
	none := make([]byte, 8)
	want := [][]byte{
		{0, 0, 0x04, 0, 0, 0, 0, 0}, none, // a
		{0x02, 0, 0, 0, 0, 0, 0, 0}, {0x02, 0, 0x04, 0, 0, 0, 0, 0}, none, // A: shift, shift+a
		{0x02, 0, 0, 0, 0, 0, 0, 0}, {0x02, 0, 0x1e, 0, 0, 0, 0, 0}, none, // !
		{0, 0, 0x28, 0, 0, 0, 0, 0}, none, // Enter
	}
	for i, w := range want {
		if got := read(t, kr, 8); !bytes.Equal(got, w) {
			t.Fatalf("report %d: got % x want % x", i, got, w)
		}
	}
	if n != 4 {
		t.Fatalf("progress %d, want 4", n)
	}
}

func TestEveryCharacterHasOneStroke(t *testing.T) {
	// Each key stroke types one character, and every layout types at least
	// printable ASCII, tab and newline.
	for id, extra := range map[string]string{"us": "", "uk": "£¬€"} {
		l := mustLayout(t, id)
		seen := map[stroke]rune{}
		for _, r := range l.chars() {
			st := l.keys[r]
			if prev, dup := seen[st]; dup {
				t.Fatalf("%s: %q and %q share a key stroke", id, prev, r)
			}
			seen[st] = r
		}
		want := "\t\n" + extra
		for r := ' '; r <= '~'; r++ {
			want += string(r)
		}
		if u := l.unsupported(want); len(u) > 0 {
			t.Fatalf("%s can't type %q", id, u)
		}
		if len(seen) != len([]rune(want)) {
			t.Fatalf("%s: %d characters, want %d", id, len(seen), len([]rune(want)))
		}
	}
}

func TestUnsupportedAndNormalize(t *testing.T) {
	got := mustLayout(t, "us").unsupported("héllo€ wörld é\x01")
	want := []string{"é", "€", "ö", "U+0001"}
	if len(got) != len(want) {
		t.Fatalf("got %q want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q want %q", got, want)
		}
	}
	if s := NormalizeText("a\r\nb\rc\n"); s != "a\nb\nc\n" {
		t.Fatalf("normalize: %q", s)
	}
}

func TestTyperRejects(t *testing.T) {
	d, _, _ := fakeDevice(t)
	ty := NewTyper(d)
	if _, err := ty.Start("", "us", false, nil); err == nil {
		t.Fatal("accepted empty text")
	}
	if _, err := ty.Start(string(bytes.Repeat([]byte("a"), MaxTypeLen+1)), "", false, nil); err == nil {
		t.Fatal("accepted text over the limit")
	}
	var ue *UnsupportedError
	if _, err := ty.Start("naïve", "uk", false, nil); !errors.As(err, &ue) || ue.Chars[0] != "ï" {
		t.Fatalf("unsupported: %v", err)
	}
	if _, err := ty.Start("a", "xx", false, nil); !errors.Is(err, ErrLayout) {
		t.Fatalf("unknown layout: %v", err)
	}
}

func TestTyperCancel(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	go func() { // drain reports like a host would
		b := make([]byte, 8)
		for {
			if _, err := kr.Read(b); err != nil {
				return
			}
		}
	}()
	ty := NewTyper(d)
	ended := make(chan TypeStatus, 1)
	if _, err := ty.Start(string(bytes.Repeat([]byte("x"), 500)), "", true, func(s TypeStatus) { ended <- s }); err != nil {
		t.Fatal(err)
	}
	if _, err := ty.Start("y", "", false, nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("second paste: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	ty.Cancel()
	select {
	case s := <-ended:
		if !s.Cancelled || s.Active || s.Done == 0 || s.Done >= s.Total {
			t.Fatalf("status after cancel: %+v", s)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("typing did not stop")
	}
}

func TestTypeNotReading(t *testing.T) {
	d := &Device{kbd: -1, mouse: -1} // as while suspended for good
	err := typeText(context.Background(), d, mustLayout(t, "us"), "a", 0, func(int) {})
	if !errors.Is(err, errNotReading) {
		t.Fatalf("got %v", err)
	}
}

func TestComboReports(t *testing.T) {
	d, kr, _ := fakeDevice(t)
	// Ctrl+Alt+Delete
	if err := pressCombo(d, []byte{0xe0, 0xe2, 0x4c}, 0); err != nil {
		t.Fatal(err)
	}
	want := [][]byte{
		{0x01, 0, 0, 0, 0, 0, 0, 0},
		{0x05, 0, 0, 0, 0, 0, 0, 0},
		{0x05, 0, 0x4c, 0, 0, 0, 0, 0},
		{0x05, 0, 0, 0, 0, 0, 0, 0},
		{0x01, 0, 0, 0, 0, 0, 0, 0},
		make([]byte, 8),
	}
	for i, w := range want {
		if got := read(t, kr, 8); !bytes.Equal(got, w) {
			t.Fatalf("report %d: got % x want % x", i, got, w)
		}
	}
}

func TestValidCombo(t *testing.T) {
	bad := [][]byte{
		nil, {0x03}, {0x66}, {0xe8}, {0x04, 0x04},
		{0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a},
	}
	for _, c := range bad {
		if ValidCombo(c) == nil {
			t.Fatalf("accepted % x", c)
		}
	}
	for _, c := range [][]byte{{0xe3}, {0xe2, 0x2b}, {0xe0, 0xe2, 0x4c}, {0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0xe1}} {
		if err := ValidCombo(c); err != nil {
			t.Fatalf("% x: %v", c, err)
		}
	}
}

// Before the keyboard goes to another computer: nothing of the paste follows.
func TestStop(t *testing.T) {
	d, kr, mr := fakeDevice(t)
	var got []byte
	read := make(chan struct{})
	go func() {
		defer close(read)
		got, _ = io.ReadAll(kr)
	}()
	go func() { _, _ = io.Copy(io.Discard, mr) }()
	ty := NewTyper(d)
	ended := make(chan TypeStatus, 1)
	if _, err := ty.Start(strings.Repeat("a", 500), "us", false, func(st TypeStatus) { ended <- st }); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	start := time.Now()
	ty.Stop()
	if took := time.Since(start); took > stopWait/2 {
		t.Errorf("took %v", took)
	}
	if st := <-ended; !st.Cancelled || st.Done == 0 || st.Done == st.Total {
		t.Fatalf("status %+v", st)
	}
	ty.Stop() // with nothing to stop
	time.Sleep(50 * time.Millisecond)
	d.Close() // ends the reader
	<-read
	if n := bytes.Count(got, []byte{0, 0, 0x04, 0, 0, 0, 0, 0}); n == 0 || n > 20 {
		t.Fatalf("%d keys pressed", n)
	}
	if !bytes.HasSuffix(got, make([]byte, 8)) {
		t.Fatal("a key stayed down")
	}
}
