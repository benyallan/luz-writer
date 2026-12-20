package filemanager

import (
	"fmt"
	"os/exec"
)

func reveal(path string) error {
	if err := exec.Command("/usr/bin/open", "-R", path).Run(); err != nil {
		return fmt.Errorf("filemanager: open -R: %w", err)
	}
	return nil
}
