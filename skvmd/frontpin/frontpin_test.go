// SPDX-License-Identifier: GPL-2.0-only

package frontpin

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func init() { cost = bcrypt.MinCost }

var quiet = log.New(io.Discard, "", 0)

func TestValidate(t *testing.T) {
	for _, good := range []string{"2580", "1357", "80214679", "1123", "1235"} {
		if err := Validate(good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	for _, bad := range []string{"", "258", "802146793", "25a0", "٢٥٨٠", "-258", "0000", "1234", "456789", "9876"} {
		if Validate(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "front-pin.json")
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	p := open(path, quiet, clock)
	if p.Enabled() {
		t.Fatal("a PIN at first")
	}
	if ok, _ := p.Check(""); ok {
		t.Fatal("unlocked without a PIN set")
	}
	if p.Set("1234") == nil || p.Enabled() {
		t.Fatal("weak PIN saved")
	}
	if err := p.Set("2580"); err != nil || !p.Enabled() {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st.Mode(), err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "2580") {
		t.Fatal("the PIN is in the file")
	}
	if ok, _ := p.Check("2581"); ok {
		t.Fatal("wrong PIN accepted")
	}
	if ok, wrong := p.Check("2580"); !ok || wrong != 0 {
		t.Fatal("right PIN refused")
	}
	// The right PIN cleared the count: five more wrong ones are free.
	for i := 1; i <= freeTries; i++ {
		if p.Wait() != 0 {
			t.Fatalf("a wait before try %d", i)
		}
		if ok, wrong := p.Check("9999"); ok || wrong != i {
			t.Fatalf("try %d: %v %d", i, ok, wrong)
		}
	}
	if p.Wait() != time.Minute {
		t.Fatalf("wait %v", p.Wait())
	}
	if ok, wrong := p.Check("2580"); ok || wrong != freeTries {
		t.Fatal("tried during the wait")
	}
	// A restart doesn't shorten the wait, or forget the count.
	now = now.Add(50 * time.Second)
	p = open(path, quiet, clock)
	if p.Wait() != time.Minute || !p.Enabled() {
		t.Fatalf("after a restart: wait %v", p.Wait())
	}
	want := []time.Duration{2, 4, 8, 16, 32, 60, 60}
	for _, w := range want {
		now = now.Add(p.Wait())
		p.Check("9999")
		if p.Wait() != w*time.Minute {
			t.Fatalf("wait %v, want %d min", p.Wait(), w)
		}
	}
	now = now.Add(p.Wait())
	if ok, _ := p.Check("2580"); !ok || p.Wait() != 0 {
		t.Fatal("right PIN refused after the wait")
	}
	// A new PIN ends the wait; the old one stops working.
	for range freeTries {
		p.Check("9999")
	}
	if err := p.Set("8024"); err != nil || p.Wait() != 0 {
		t.Fatal("still waiting after a new PIN")
	}
	if ok, _ := p.Check("2580"); ok {
		t.Fatal("old PIN accepted")
	}
	if err := p.Set(""); err != nil || p.Enabled() || open(path, quiet, clock).Enabled() {
		t.Fatal("not removed")
	}
	if p.Set("") != nil || p.Changes() != 3 {
		t.Fatalf("changes %d", p.Changes())
	}
}

func TestCutPower(t *testing.T) {
	// Restarting before the answer must cost a try as well.
	path := filepath.Join(t.TempDir(), "front-pin.json")
	p := Open(path, quiet)
	p.Set("2580")
	for i := 1; i <= 3; i++ {
		p.Check("9999")
		p = Open(path, quiet)
	}
	if p.s.Wrong != 3 {
		t.Fatalf("%d tries counted", p.s.Wrong)
	}
}

func TestCannotCount(t *testing.T) {
	// A try that can't be saved isn't made, not even with the right PIN.
	dir := filepath.Join(t.TempDir(), "data")
	os.Mkdir(dir, 0o700)
	path := filepath.Join(dir, "front-pin.json")
	p := Open(path, quiet)
	p.Set("2580")
	os.Rename(dir, dir+"-gone")
	if ok, _ := p.Check("2580"); ok {
		t.Fatal("accepted without counting")
	}
	os.Rename(dir+"-gone", dir)
	if ok, _ := p.Check("2580"); !ok {
		t.Fatal("not accepted once it can be saved again")
	}
}

func TestDamaged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "front-pin.json")
	for _, b := range []string{"", "{", `{"hash":""}`, `{"hash":"x"}`, "null", `{"wrong":3}`} {
		os.WriteFile(path, []byte(b), 0o600)
		p := Open(path, quiet)
		if !p.Enabled() {
			t.Fatalf("%q: open to everyone", b)
		}
		for _, pin := range []string{"", "2580"} {
			if ok, _ := p.Check(pin); ok {
				t.Fatalf("%q: opened with %q", b, pin)
			}
		}
		if err := p.Set("2580"); err != nil {
			t.Fatal(err)
		}
		if ok, _ := p.Check("2580"); !ok {
			t.Fatalf("%q: the new PIN doesn't work", b)
		}
	}
}
