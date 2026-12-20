package filemanager

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

// openTimeout bounds the wait for open, which returns once Finder took the request.
const openTimeout = 5 * time.Second

func reveal(path string) error {
	ctx, cancel := context.WithTimeout(context.Background(), openTimeout)
	defer cancel()
	err := exec.CommandContext(ctx, "/usr/bin/open", "-R", path).Run()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("filemanager: open -R: Finder did not answer")
	}
	if err != nil {
		return fmt.Errorf("filemanager: open -R: %w", err)
	}
	return nil
}
