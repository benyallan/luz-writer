package fsutil

import (
	"errors"
	"testing"
)

func TestTryLock(t *testing.T) {
	dir := t.TempDir()
	release, err := TryLock(dir, "x.lock")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLock(dir, "x.lock"); !errors.Is(err, ErrLocked) {
		t.Errorf("a second lock: %v", err)
	}
	other, err := TryLock(dir, "y.lock")
	if err != nil {
		t.Fatal(err)
	}
	other()
	release()
	again, err := TryLock(dir, "x.lock")
	if err != nil {
		t.Fatalf("after the release: %v", err)
	}
	again()
	if _, err := TryLock(dir+"/none", "x.lock"); err == nil || errors.Is(err, ErrLocked) {
		t.Errorf("no directory: %v", err)
	}
}
