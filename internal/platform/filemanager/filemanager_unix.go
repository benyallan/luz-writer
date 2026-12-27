//go:build !windows && !darwin

package filemanager

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// showItemsTimeout bounds the D-Bus call; a file manager that has to start takes a moment. A
// variable only for the tests.
var showItemsTimeout = 5 * time.Second

// busTimeout bounds the question whether the session bus answers at all.
var busTimeout = time.Second

// reveal asks the desktop's file manager over D-Bus (org.freedesktop.FileManager1) to select
// path. When there is none it opens the parent directory with xdg-open, with nothing selected.
// When one was asked but has not answered in time, it is left to open its window: xdg-open
// would open a second one. That holds only if the session bus answers; if not, nobody was asked.
func reveal(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), showItemsTimeout)
	defer cancel()
	if exec.CommandContext(ctx, "dbus-send", showItemsArgs(path)...).Run() == nil || (ctx.Err() != nil && busAnswers()) {
		return nil
	}
	cmd := exec.Command("xdg-open", filepath.Dir(path))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("filemanager: xdg-open: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// busAnswers reports whether the session bus itself answers a call.
func busAnswers() bool {
	ctx, cancel := context.WithTimeout(context.Background(), busTimeout)
	defer cancel()
	return exec.CommandContext(ctx, "dbus-send", "--session", "--print-reply",
		"--dest=org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.GetId").Run() == nil
}

// showItemsArgs returns the dbus-send arguments that select path. dbus-send splits an array at
// every comma, so commas are percent-encoded on top of the URI escaping.
func showItemsArgs(path string) []string {
	uri := (&url.URL{Scheme: "file", Path: path}).String()
	return []string{
		"--session", "--print-reply", "--dest=org.freedesktop.FileManager1",
		"/org/freedesktop/FileManager1", "org.freedesktop.FileManager1.ShowItems",
		"array:string:" + strings.ReplaceAll(uri, ",", "%2C"), "string:",
	}
}
