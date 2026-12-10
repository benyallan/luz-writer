package engines

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CommandRunner runs external programs. It exists so that code which starts
// TeX binaries can be tested with a fake (luz-context EXTERNAL_PROCS).
type CommandRunner interface {
	// LookPath resolves a program name to an absolute path.
	LookPath(name string) (string, error)
	// Run starts name with args in dir and waits for it to exit. It returns
	// what the program wrote to stdout and stderr.
	Run(ctx context.Context, dir string, name string, args ...string) (stdout, stderr []byte, err error)
}

// DefaultMaxOutputBytes is how much stdout and how much stderr ExecRunner
// keeps when MaxOutputBytes is zero. Anything past it is discarded.
const DefaultMaxOutputBytes = 1 << 20 // 1 MiB

// ErrRelativePath is returned when a program would be resolved from, or run
// by, a relative path (a relative PATH entry or the current directory).
var ErrRelativePath = errors.New("relative program path refused")

// ExecRunner is the CommandRunner backed by os/exec. It never uses a shell:
// arguments go to the program as a slice. The zero value is ready to use.
type ExecRunner struct {
	// MaxOutputBytes bounds what is kept from stdout and, separately, from
	// stderr. Zero means DefaultMaxOutputBytes.
	MaxOutputBytes int
}

// LookPath resolves name on PATH. Unlike exec.LookPath it refuses any result
// that is not absolute, so a binary found through a relative PATH entry or
// the current directory is never returned.
func (ExecRunner) LookPath(name string) (string, error) {
	p, err := exec.LookPath(name)
	if err != nil {
		if errors.Is(err, exec.ErrDot) {
			return "", fmt.Errorf("engines: look up %q: %w", name, ErrRelativePath)
		}
		return "", err
	}
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("engines: look up %q: %w", name, ErrRelativePath)
	}
	return p, nil
}

// Run starts name directly (no shell) and waits for it. name must be an
// absolute path or a bare program name; a bare name is resolved with
// LookPath. Output beyond MaxOutputBytes is dropped. When ctx is done the
// process and all of its descendants are killed (see newProcessTree for how
// each platform does it).
func (r ExecRunner) Run(ctx context.Context, dir string, name string, args ...string) ([]byte, []byte, error) {
	if !filepath.IsAbs(name) {
		if strings.ContainsRune(name, filepath.Separator) || strings.ContainsRune(name, '/') {
			return nil, nil, fmt.Errorf("engines: run %q: %w", name, ErrRelativePath)
		}
		p, err := r.LookPath(name)
		if err != nil {
			return nil, nil, err
		}
		name = p
	}
	limit := r.MaxOutputBytes
	if limit <= 0 {
		limit = DefaultMaxOutputBytes
	}
	stdout := &cappedBuffer{limit: limit}
	stderr := &cappedBuffer{limit: limit}

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	// If the program leaves children holding the pipes open after it is
	// killed, stop waiting for them shortly after.
	cmd.WaitDelay = time.Second

	// The program and everything it spawns form one process tree. When ctx
	// is done the whole tree is killed, not only the direct child, and any
	// descendant still alive once the program has exited is killed too.
	tree := newProcessTree(cmd)
	if err := tree.start(); err != nil {
		return stdout.Bytes(), stderr.Bytes(), err
	}
	err := cmd.Wait()
	tree.release()
	return stdout.Bytes(), stderr.Bytes(), err
}

// cappedBuffer keeps the first limit bytes written to it and silently drops
// the rest. It always reports a full write so the producer is not blocked.
type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *cappedBuffer) Bytes() []byte { return b.buf.Bytes() }
