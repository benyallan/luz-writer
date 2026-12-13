package engines

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// probeTimeout bounds each engine's `--version` run (card LW-029).
const probeTimeout = 5 * time.Second

// EngineStatus reports whether a registered engine is installed and usable
// (specs/03 §2.3, D-06). It is the DTO TypographyBridge.ListEngines returns.
//
// BinaryPath is set whenever a binary was found, even if running it failed;
// Available is true only when `<binary> --version` succeeded.
type EngineStatus struct {
	EngineID     string   `json:"engineId"`
	DisplayName  string   `json:"displayName"`
	IsDefault    bool     `json:"isDefault"`
	Available    bool     `json:"available"`
	BinaryPath   string   `json:"binaryPath,omitempty"`
	Version      string   `json:"version,omitempty"`
	Capabilities []string `json:"capabilities"` // never nil, so JSON is always an array
}

// clone returns a copy of s that shares no memory with it.
func (s EngineStatus) clone() EngineStatus {
	caps := make([]string, len(s.Capabilities))
	copy(caps, s.Capabilities)
	s.Capabilities = caps
	return s
}

// EngineProbe finds the registered TeX engines and reads their versions. The
// first ProbeAll result is cached; Refresh probes again. It is safe for
// concurrent use: concurrent callers share one probe run instead of each
// starting their own.
type EngineProbe struct {
	runner    CommandRunner
	extraDirs []string
	registry  *Registry
	timeout   time.Duration // per engine; probeTimeout outside tests

	mu       sync.Mutex
	cache    []EngineStatus // nil until a probe run completes
	inflight *probeCall     // newest probe run still going, or nil
	gen      uint64         // id of the newest probe run started
}

// probeCall is one probe run that any number of callers can wait on.
type probeCall struct {
	gen    uint64
	done   chan struct{}
	result []EngineStatus // written once before done is closed
}

// NewEngineProbe returns a probe of the default registry's engines that runs
// programs through r. extraDirs (for example a portable TinyTeX bin
// directory) are searched, in order, before PATH. Relative extraDirs are
// ignored. r must be an EnvRunner (ExecRunner is) for any engine to be
// reported available: the version run never inherits the parent environment.
func NewEngineProbe(r CommandRunner, extraDirs ...string) *EngineProbe {
	dirs := make([]string, 0, len(extraDirs))
	for _, d := range extraDirs {
		if d != "" && filepath.IsAbs(d) {
			dirs = append(dirs, filepath.Clean(d))
		}
	}
	return &EngineProbe{
		runner:    r,
		extraDirs: dirs,
		registry:  DefaultRegistry(),
		timeout:   probeTimeout,
	}
}

// ProbeAll returns the status of every registered engine, in registry All()
// order. After the first run completes its result is cached. If ctx ends
// before a result is ready, every engine is reported unavailable and the
// shared run carries on in the background to fill the cache.
func (p *EngineProbe) ProbeAll(ctx context.Context) []EngineStatus {
	p.mu.Lock()
	if p.cache != nil {
		out := cloneStatuses(p.cache)
		p.mu.Unlock()
		return out
	}
	call := p.inflight
	if call == nil {
		call = p.startLocked(ctx)
	}
	p.mu.Unlock()
	return p.wait(ctx, call)
}

// Refresh probes every engine again, ignoring the cache, and caches the new
// result. Order is registry All().
func (p *EngineProbe) Refresh(ctx context.Context) []EngineStatus {
	p.mu.Lock()
	call := p.startLocked(ctx)
	p.mu.Unlock()
	return p.wait(ctx, call)
}

// startLocked starts a probe run. p.mu must be held.
func (p *EngineProbe) startLocked(ctx context.Context) *probeCall {
	p.gen++
	call := &probeCall{gen: p.gen, done: make(chan struct{})}
	p.inflight = call
	// The run is shared with other callers, so one caller's cancellation
	// must not cut it short. Each engine is still bounded by p.timeout.
	runCtx := context.WithoutCancel(ctx)
	go func() {
		res := p.probe(runCtx)
		p.mu.Lock()
		call.result = res
		// A newer run (from Refresh) owns the cache; don't overwrite it
		// with an older result.
		if call.gen == p.gen {
			p.cache = res
			p.inflight = nil
		}
		p.mu.Unlock()
		close(call.done)
	}()
	return call
}

// wait returns call's result, or an all-unavailable result if ctx ends first.
func (p *EngineProbe) wait(ctx context.Context, call *probeCall) []EngineStatus {
	select {
	case <-call.done:
		return cloneStatuses(call.result)
	case <-ctx.Done():
		return p.unavailable()
	}
}

// probe checks every engine concurrently. One engine's failure, or even a
// panic in the runner, never affects the others.
func (p *EngineProbe) probe(ctx context.Context) []EngineStatus {
	all := p.registry.All()
	out := make([]EngineStatus, len(all))
	var wg sync.WaitGroup
	for i, e := range all {
		out[i] = baseStatus(e)
		wg.Go(func() {
			defer func() {
				if recover() != nil {
					out[i].Available = false
					out[i].Version = ""
				}
			}()
			p.probeOne(ctx, &out[i], e.Binary)
		})
	}
	wg.Wait()
	return out
}

// probeOne resolves binary and runs `<binary> --version` through RunWith with
// the TexEnv environment, filling st. Its working directory and HOME are a
// fresh temp dir, removed afterwards. No limits or trampoline apply: the
// binary is the resolved engine itself and runs no document.
func (p *EngineProbe) probeOne(ctx context.Context, st *EngineStatus, binary string) {
	path, ok := p.resolve(binary)
	if !ok {
		return
	}
	st.BinaryPath = path

	// The probe runs under the same ADR-0002 §2 environment as an export,
	// never the parent's, so it gets no TEXINPUTS, TEXMFCNF, user PATH and so
	// on. A runner that cannot pass an explicit environment reports the
	// engine as unavailable rather than falling back to an inherited one.
	er, ok := p.runner.(EnvRunner)
	if !ok {
		return
	}
	home, err := os.MkdirTemp("", "luz-engine-probe-")
	if err != nil {
		return
	}
	defer os.RemoveAll(home)
	// TexEnv points TMPDIR (TMP and TEMP on Windows) at <home>/.tmp; it must
	// exist, like the export run's makeRunDirs creates it.
	if err := os.Mkdir(filepath.Join(home, TexTmpDir), 0o700); err != nil {
		return
	}

	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	opts := RunOptions{Dir: home, Env: TexEnv(path, home, "", runtime.GOOS, os.Getenv)}
	stdout, stderr, err := er.RunWith(ctx, opts, path, "--version")
	if err != nil || ctx.Err() != nil {
		return
	}
	out := stdout
	if len(strings.TrimSpace(string(out))) == 0 {
		out = stderr
	}
	st.Version = firstLine(string(out))
	st.Available = true
}

// resolve finds binary in extraDirs, then on PATH via the runner. It only
// returns absolute paths.
func (p *EngineProbe) resolve(binary string) (string, bool) {
	name := binary
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	for _, dir := range p.extraDirs {
		cand := filepath.Join(dir, name)
		if isExecutableFile(cand) {
			return cand, true
		}
	}
	path, err := p.runner.LookPath(binary)
	if err != nil || path == "" || !filepath.IsAbs(path) {
		return "", false
	}
	return path, true
}

// isExecutableFile reports whether path (after following symlinks) is a
// regular file that can be executed.
func isExecutableFile(path string) bool {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS == "windows" {
		return true
	}
	return fi.Mode().Perm()&0o111 != 0
}

// firstLine returns the first non-empty line of s, trimmed.
func firstLine(s string) string {
	for line := range strings.Lines(s) {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return ""
}

// unavailable reports every engine as not available.
func (p *EngineProbe) unavailable() []EngineStatus {
	all := p.registry.All()
	out := make([]EngineStatus, len(all))
	for i, e := range all {
		out[i] = baseStatus(e)
	}
	return out
}

// baseStatus returns e's status before probing: not available.
func baseStatus(e Engine) EngineStatus {
	caps := make([]string, len(e.Capabilities))
	for i, c := range e.Capabilities {
		caps[i] = string(c)
	}
	return EngineStatus{
		EngineID:     e.ID,
		DisplayName:  e.DisplayName,
		IsDefault:    e.IsDefault,
		Capabilities: caps,
	}
}

func cloneStatuses(in []EngineStatus) []EngineStatus {
	out := make([]EngineStatus, len(in))
	for i, s := range in {
		out[i] = s.clone()
	}
	return out
}
