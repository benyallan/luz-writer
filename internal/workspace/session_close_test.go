package workspace

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// LW-342: the process may end right after Close, so Close waits for a save of the session.
func TestService_CloseWaitsForASessionSave(t *testing.T) {
	s := NewService(nil, nil)
	root := filepath.Join(t.TempDir(), "book")
	m, err := s.Create(root, "Book", "")
	if err != nil {
		t.Fatal(err)
	}
	s.sessionMu.Lock() // as a save in progress does
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case <-closed:
		t.Fatal("Close returned while the session was being saved")
	case <-time.After(100 * time.Millisecond):
	}
	if got, err := s.Root(); err != nil || got != root {
		t.Fatalf("the project closed under the save: %q, %v", got, err)
	}
	s.sessionMu.Unlock()
	if err := <-closed; err != nil {
		t.Fatal(err)
	}

	// A save that comes after it is refused, and does not hang.
	for name, save := range map[string]func() error{
		"main":      func() error { return s.SaveSession(m.ProjectID, DefaultSession()) },
		"companion": func() error { return s.SaveCompanionSession("w", m.ProjectID, DefaultSession()) },
	} {
		if err := save(); !errors.Is(err, ErrProjectNotOpen) {
			t.Errorf("%s: %v, want ErrProjectNotOpen", name, err)
		}
	}
}

// A save that waits for its turn while the project closes writes nothing.
func TestService_SessionSaveAfterCloseWritesNothing(t *testing.T) {
	s := NewService(nil, nil)
	m, err := s.Create(filepath.Join(t.TempDir(), "book"), "Book", "")
	if err != nil {
		t.Fatal(err)
	}
	s.sessionMu.Lock()
	saved := make(chan error, 2)
	go func() { saved <- s.SaveSession(m.ProjectID, DefaultSession()) }()
	go func() { saved <- s.SaveCompanionSession("w", m.ProjectID, DefaultSession()) }()
	time.Sleep(50 * time.Millisecond) // both are now waiting
	s.mu.Lock()
	if err := s.closeLocked(); err != nil {
		t.Fatal(err)
	}
	s.mu.Unlock()
	s.sessionMu.Unlock()
	for range 2 {
		if err := <-saved; !errors.Is(err, ErrProjectNotOpen) {
			t.Errorf("%v, want ErrProjectNotOpen", err)
		}
	}
}

func TestLockWithin(t *testing.T) {
	var mu sync.Mutex
	if !lockWithin(&mu, 0) {
		t.Fatal("a free lock was not taken")
	}
	if lockWithin(&mu, 20*time.Millisecond) {
		t.Fatal("a held lock was taken")
	}
	time.AfterFunc(20*time.Millisecond, mu.Unlock)
	if !lockWithin(&mu, 5*time.Second) {
		t.Fatal("gave up although the lock was free in time")
	}
}
