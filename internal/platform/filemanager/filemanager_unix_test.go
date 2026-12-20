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
	script := func(name, body string) {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script("dbus-send", "exit 1")
	script("xdg-open", `printf '%s' "$*" > "`+out+`.tmp" && /bin/mv "`+out+`.tmp" "`+out+`"`)
	t.Setenv("PATH", bin)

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
