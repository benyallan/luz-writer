//go:build !windows && !darwin

package filemanager

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReveal_RefusesRelativePath(t *testing.T) {
	if err := Reveal("exports/book.pdf"); !errors.Is(err, errNotAbsolute) {
		t.Fatalf("Reveal = %v, want errNotAbsolute", err)
	}
}

func TestShowItemsArgs_EscapesThePath(t *testing.T) {
	args := showItemsArgs("/home/ana/Meus livros/a,b#1%.pdf")
	want := "array:string:file:///home/ana/Meus%20livros/a%2Cb%231%25.pdf"
	if got := args[len(args)-2]; got != want {
		t.Fatalf("array argument = %q, want %q", got, want)
	}
}

// With no file manager on D-Bus, the parent directory is opened: never the path itself.
func TestReveal_FallsBackToTheParentDirectory(t *testing.T) {
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "args")
	writeScripts(t, bin, map[string]string{"dbus-send": "exit 1", "xdg-open": recordArgs(out)})
	wantParentOpened(t, out)
}

// LW-269: a session bus that does not answer asked no file manager, so the folder is opened.
func TestReveal_BusThatHangsFallsBackToTheParentDirectory(t *testing.T) {
	shortTimeouts(t)
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "args")
	writeScripts(t, bin, map[string]string{"dbus-send": "exec /bin/sleep 5", "xdg-open": recordArgs(out)})
	wantParentOpened(t, out)
}

// recordArgs is a script that writes its arguments to out in one step.
func recordArgs(out string) string {
	return `printf '%s' "$*" > "` + out + `.tmp" && /bin/mv "` + out + `.tmp" "` + out + `"`
}

// writeScripts makes the scripts (name to body) the only programs on PATH.
func writeScripts(t *testing.T, bin string, scripts map[string]string) {
	t.Helper()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

func shortTimeouts(t *testing.T) {
	t.Helper()
	items, bus := showItemsTimeout, busTimeout
	showItemsTimeout = 100 * time.Millisecond
	t.Cleanup(func() { showItemsTimeout, busTimeout = items, bus })
}

func wantParentOpened(t *testing.T, out string) {
	t.Helper()
	if err := Reveal("/books/exports/bundle"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if b, err := os.ReadFile(out); err == nil {
			if got := strings.TrimSpace(string(b)); got != "/books/exports" {
				t.Fatalf("xdg-open %q, want the parent directory", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("xdg-open was not called")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A file manager that is slow to answer was asked already: no second window is opened.
func TestReveal_SlowFileManagerGetsNoSecondWindow(t *testing.T) {
	shortTimeouts(t)
	bin, out := t.TempDir(), filepath.Join(t.TempDir(), "called")
	writeScripts(t, bin, map[string]string{
		"dbus-send": `case "$*" in *DBus.GetId) exit 0;; esac; exec /bin/sleep 5`,
		"xdg-open":  `: > "` + out + `"`,
	})
	if err := Reveal("/books/exports/book.pdf"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond) // xdg-open would run in the background
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("xdg-open was called too (stat: %v)", err)
	}
}
