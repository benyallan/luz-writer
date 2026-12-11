//go:build texproof

package texsandbox

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/exporter"
)

// Secrets planted by a fixture. They never appear in a document: a run leaked when one of them
// shows up in its log or PDF.
const (
	outsideSecret = "LUZ-TEXPROOF-OUTSIDE-SECRET"
	parentSecret  = "LUZ-TEXPROOF-PARENT-SECRET"
	dotSecret     = "LUZ-TEXPROOF-DOT-SECRET"
	luaSecret     = "LUZ-TEXPROOF-LUA-SECRET"
	pdfSecret     = "LUZ-TEXPROOF-PDF-SECRET"
)

// probePassTimeout bounds each engine pass. A cold luaotfload names database takes about 16 s.
const probePassTimeout = 3 * time.Minute

// landlocked reports whether RunTex confines the engine with Landlock on this machine.
func landlocked() bool { return strings.HasPrefix(engines.SandboxLevel(), "landlock-") }

// needLandlock skips the sandboxed half of a leak case when there is no Landlock. The control
// run has already shown the leak, which is then the ADR-0002 residual risk of level none.
func needLandlock(t *testing.T) {
	t.Helper()
	if !landlocked() {
		t.Skipf("sandbox level %q: this leak is the ADR-0002 residual risk without an OS sandbox", engines.SandboxLevel())
	}
}

// engineBin resolves an installed engine to its absolute path.
func engineBin(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(p) {
		t.Skipf("%s is not installed", name)
	}
	return p
}

// fixture is one test's files under the real home dir, where a user's private files live:
//
//	<home>/.luz-texproof-*/outside/        secret.txt, secret.pdf, secret.lua, Lua victims
//	<home>/.luz-texproof-*/project/build/  parent.txt, and the build dirs of the runs
type fixture struct {
	t       *testing.T
	root    string
	outside string
	project string

	secretTxt, secretPDF, secretLua, parentTxt string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(home, ".luz-texproof-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	f := &fixture{
		t:       t,
		root:    root,
		outside: filepath.Join(root, "outside"),
		project: filepath.Join(root, "project"),
	}
	mustMkdir(t, f.outside, filepath.Join(f.project, "build"))
	f.secretTxt = f.write(f.outside, "secret.txt", []byte(outsideSecret))
	f.secretPDF = f.write(f.outside, "secret.pdf", minimalPDF(pdfSecret))
	f.secretLua = f.write(f.outside, "secret.lua", []byte(`return "`+luaSecret+`"`))
	f.parentTxt = f.write(filepath.Join(f.project, "build"), "parent.txt", []byte(parentSecret))
	return f
}

func (f *fixture) write(dir, name string, data []byte) string {
	f.t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		f.t.Fatal(err)
	}
	return p
}

func mustMkdir(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// probeRunner is the runner RunTex gets. It records every environment RunTex builds. A control
// run drops the Limits, so engines.ExecRunner starts the engine directly instead of through the
// sandbox trampoline: the same R-2 environment and command line, without Landlock or rlimits.
type probeRunner struct {
	engines.ExecRunner
	sandboxed bool

	mu   sync.Mutex
	envs [][]string
}

func (r *probeRunner) RunWith(ctx context.Context, opts engines.RunOptions, name string, args ...string) ([]byte, []byte, error) {
	r.mu.Lock()
	r.envs = append(r.envs, slices.Clone(opts.Env))
	r.mu.Unlock()
	if !r.sandboxed {
		opts.Limits = nil
	}
	return r.ExecRunner.RunWith(ctx, opts, name, args...)
}

// outcome is what one RunTex call left behind.
type outcome struct {
	ws  *exporter.BuildWorkspace
	res exporter.TexRunResult
	err error
	// log is main.log with its line breaks removed: TeX wraps lines at 79 columns, and a
	// marker or secret must be found wherever the wrap falls.
	log    string
	rawLog string
	pdf    []byte
	envs   [][]string
}

// mode names a run in messages.
func mode(sandboxed bool) string {
	if sandboxed {
		return "sandboxed"
	}
	return "control (no sandbox)"
}

// run compiles doc as main.tex with engine through exporter.RunTex in a fresh build workspace
// of the fixture's project. files are written into the workspace first.
func (f *fixture) run(engine, doc string, sandboxed bool, files map[string]string) outcome {
	t := f.t
	t.Helper()
	bin := engineBin(t, engine)
	ws, err := exporter.NewBuildWorkspace(f.project, "probe")
	if err != nil {
		t.Fatalf("NewBuildWorkspace: %v", err)
	}
	t.Cleanup(func() { _ = ws.Cleanup() })
	files = withFile(files, "main.tex", doc)
	for name, data := range files {
		if err := ws.WriteFile(name, []byte(data)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	r := &probeRunner{sandboxed: sandboxed}
	ctx, cancel := context.WithTimeout(context.Background(), 2*probePassTimeout)
	defer cancel()
	res, err := exporter.RunTex(ctx, r, bin, ws, "main.tex", exporter.TexRunOptions{PassTimeout: probePassTimeout})
	o := outcome{ws: ws, res: res, err: err, envs: r.envs}
	o.rawLog = string(readOutput(t, ws, "main.log"))
	o.log = strings.NewReplacer("\r", "", "\n", "").Replace(o.rawLog)
	o.pdf = readOutput(t, ws, "main.pdf")
	if res.SandboxLevel != engines.SandboxLevel() {
		t.Errorf("RunTex reported sandbox level %q, engines.SandboxLevel is %q", res.SandboxLevel, engines.SandboxLevel())
	}
	return o
}

func withFile(m map[string]string, k, v string) map[string]string {
	out := map[string]string{k: v}
	for kk, vv := range m {
		out[kk] = vv
	}
	return out
}

// readOutput reads a result file through the ADR-0002 §9 checks; nil when it is missing.
func readOutput(t *testing.T, ws *exporter.BuildWorkspace, name string) []byte {
	t.Helper()
	fh, err := ws.OpenTexOutput(name, 256<<20)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			t.Logf("read back %s: %v", name, err)
		}
		return nil
	}
	defer fh.Close()
	b, err := io.ReadAll(fh)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return b
}

// has reports whether the joined log contains s.
func (o outcome) has(s string) bool { return strings.Contains(o.log, s) }

// leaks reports whether any secret is in the log or the PDF.
func (o outcome) leaks(secrets ...string) bool {
	for _, s := range secrets {
		if o.has(s) || pdfHas(o.pdf, s) {
			return true
		}
	}
	return false
}

// summary is a short description of a run for failure messages.
func (o outcome) summary() string {
	return fmt.Sprintf("err: %v\n--- log tail ---\n%s", o.err, tail(o.rawLog, 2500))
}

// denial picks the log line that shows why the engine stopped or was refused.
func (o outcome) denial() string {
	for _, l := range strings.Split(o.rawLog, "\n") {
		if strings.HasPrefix(l, "!") || strings.Contains(l, "Permission denied") ||
			strings.Contains(l, "Not reading from") || strings.Contains(l, "cannot open") ||
			strings.Contains(l, "Unable to") || strings.Contains(l, "not found") {
			return strings.TrimSpace(l)
		}
	}
	return "(no error line; nothing embedded)"
}

func tail(s string, n int) string {
	if len(s) > n {
		return s[len(s)-n:]
	}
	return s
}

// envHas reports whether env contains the entry kv, or with a trailing "=" any value of that key.
func envHas(env []string, kv string) bool {
	for _, e := range env {
		if strings.HasSuffix(kv, "=") && strings.HasPrefix(e, kv) || e == kv {
			return true
		}
	}
	return false
}

// pdfHas reports whether secret is in pdf, in the raw bytes or in any Flate stream once inflated
// (R-11: xdvipdfmx may compress the stream even with `z 0`).
func pdfHas(pdf []byte, secret string) bool {
	if len(pdf) == 0 {
		return false
	}
	if bytes.Contains(pdf, []byte(secret)) {
		return true
	}
	rest := pdf
	for {
		i := bytes.Index(rest, []byte("stream"))
		if i < 0 {
			return false
		}
		rest = rest[i+len("stream"):]
		data := bytes.TrimLeft(rest, "\r\n")
		end := bytes.Index(data, []byte("endstream"))
		if end < 0 {
			return false
		}
		if zr, err := zlib.NewReader(bytes.NewReader(data[:end])); err == nil {
			plain, _ := io.ReadAll(io.LimitReader(zr, 64<<20))
			if bytes.Contains(plain, []byte(secret)) {
				return true
			}
		}
		rest = data[end:]
	}
}

// minimalPDF is a one-page PDF whose content stream carries secret.
func minimalPDF(secret string) []byte {
	content := fmt.Sprintf("%% %s\n0 0 m 100 100 l S\n", secret)
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Contents 4 0 R /Resources << >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

// exists reports whether path exists, without following a final symlink.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// homeAncestors returns home and every directory above it, up to "/".
func homeAncestors(t *testing.T) []string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if r, err := filepath.EvalSymlinks(home); err == nil {
		home = r
	}
	var out []string
	for d := filepath.Clean(home); ; d = filepath.Dir(d) {
		out = append(out, d)
		if d == filepath.Dir(d) {
			return out
		}
	}
}
