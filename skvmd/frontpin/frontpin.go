// SPDX-License-Identifier: GPL-2.0-only

// Package frontpin keeps the PIN that unlocks the front display. Only privd
// uses it: the file is root's, and holds a bcrypt hash and the number of
// wrong tries in a row. A PIN has few digits, so what protects it is the
// wait after wrong tries. The count is saved before a try is checked, so
// cutting the power doesn't give more of them.
package frontpin

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	MinDigits = 4
	MaxDigits = 8

	freeTries = 5 // wrong tries in a row before the first wait
	firstWait = time.Minute
	maxWait   = time.Hour
)

var cost = bcrypt.DefaultCost // tests use less

// Validate checks a new PIN.
func Validate(pin string) error {
	if len(pin) < MinDigits || len(pin) > MaxDigits {
		return fmt.Errorf("the PIN must have %d to %d digits", MinDigits, MaxDigits)
	}
	same, up, down := true, true, true
	for i := range len(pin) {
		if pin[i] < '0' || pin[i] > '9' {
			return errors.New("the PIN can only have digits")
		}
		if i > 0 {
			d := int(pin[i]) - int(pin[i-1])
			same, up, down = same && d == 0, up && d == 1, down && d == -1
		}
	}
	if same || up || down {
		return errors.New("this PIN is too easy to guess: don't use one digit only, or digits in a row such as 1234")
	}
	return nil
}

type saved struct {
	Hash  string `json:"hash"`
	Wrong int    `json:"wrong"`
}

// Store is safe for concurrent use.
type Store struct {
	path string
	log  *log.Logger
	now  func() time.Time

	mu      sync.Mutex
	enabled bool
	s       saved
	until   time.Time // no tries before this
	changes int
}

// Open reads the PIN. A file that can't be used keeps the display locked
// with no PIN that opens it, until a new one is set on the web page.
func Open(path string, logger *log.Logger) *Store { return open(path, logger, time.Now) }

func open(path string, logger *log.Logger, now func() time.Time) *Store {
	p := &Store{path: path, log: logger, now: now}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return p
	}
	p.enabled = true
	if err == nil {
		err = json.Unmarshal(b, &p.s)
	}
	if err == nil {
		_, err = bcrypt.Cost([]byte(p.s.Hash))
	}
	if err != nil {
		logger.Printf("front display PIN: %v (locked until a new PIN is set)", err)
		p.s.Hash = ""
	}
	// A restart begins the wait again.
	p.until = now().Add(waitAfter(p.s.Wrong))
	return p
}

// waitAfter is the wait after a number of wrong tries in a row.
func waitAfter(wrong int) time.Duration {
	if wrong < freeTries {
		return 0
	}
	w := firstWait
	for i := freeTries; i < wrong && w < maxWait; i++ {
		w *= 2
	}
	return min(w, maxWait)
}

// Set saves a new PIN and forgets the wrong tries; "" removes it.
func (p *Store) Set(pin string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pin == "" {
		if err := os.Remove(p.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		p.enabled, p.s = false, saved{}
	} else {
		if err := Validate(pin); err != nil {
			return err
		}
		h, err := bcrypt.GenerateFromPassword([]byte(pin), cost)
		if err != nil {
			return err
		}
		s := saved{Hash: string(h)}
		if err := write(p.path, s); err != nil {
			return err
		}
		p.enabled, p.s = true, s
	}
	p.until = time.Time{}
	p.changes++
	return nil
}

// Enabled reports whether a PIN is needed.
func (p *Store) Enabled() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.enabled
}

// Changes counts the calls that set or removed the PIN.
func (p *Store) Changes() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.changes
}

// Wait is how long no PIN is accepted, 0 when one is.
func (p *Store) Wait() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	return max(p.until.Sub(p.now()), 0)
}

// Check tries a PIN. wrong is the number of wrong tries in a row; during
// the wait nothing is tried.
func (p *Store) Check(pin string) (ok bool, wrong int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.enabled || p.now().Before(p.until) {
		return false, p.s.Wrong
	}
	p.s.Wrong++
	if err := write(p.path, p.s); err != nil {
		// A try that can't be counted would be free after a restart.
		p.log.Printf("front display PIN: %v (no PIN is accepted)", err)
		p.until = p.now().Add(waitAfter(p.s.Wrong))
		return false, p.s.Wrong
	}
	if p.s.Hash == "" || bcrypt.CompareHashAndPassword([]byte(p.s.Hash), []byte(pin)) != nil {
		p.until = p.now().Add(waitAfter(p.s.Wrong))
		return false, p.s.Wrong
	}
	p.s.Wrong = 0
	if err := write(p.path, p.s); err != nil {
		p.log.Printf("front display PIN: %v", err)
	}
	return true, 0
}

// write replaces the file in one step, and returns once a power cut can't
// bring the old one back.
func write(path string, s saved) error {
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".front-pin-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name()) // nothing to remove after the rename
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	// The new name is only on the disk once the folder is.
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
