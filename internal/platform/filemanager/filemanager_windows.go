package filemanager

import (
	"fmt"
	"os/exec"
	"syscall"
)

func reveal(path string) error {
	cmd := exec.Command("explorer.exe")
	// explorer parses its command line itself and needs the quotes around the path only, which
	// os/exec would not write. A Windows path cannot hold a double quote.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + path + `"`}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("filemanager: explorer: %w", err)
	}
	// explorer exits with 1 even when it worked, so its result says nothing.
	go func() { _ = cmd.Wait() }()
	return nil
}
