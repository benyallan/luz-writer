package exporter

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// The tests in this file run the installed TeX engines through engines.ExecRunner and, on Unix,
// the sandbox trampoline (this test binary, see TestMain). They are opt-in: LUZ_TEX_SMOKE=1.

func texSmoke(t *testing.T, engine string) string {
	t.Helper()
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to run the real TeX engines")
	}
	p, err := exec.LookPath(engine)
	if err != nil || !filepath.IsAbs(p) {
		t.Skipf("%s not installed", engine)
	}
	return p
}

// smokeRun writes main.tex into a fresh workspace and runs RunTex on it.
func smokeRun(t *testing.T, binary, tex string, opts TexRunOptions) (*BuildWorkspace, TexRunResult, error) {
	t.Helper()
	ws := newWS(t, t.TempDir(), "smoke")
	if err := ws.WriteFile("main.tex", []byte(tex)); err != nil {
		t.Fatal(err)
	}
	res, err := RunTex(context.Background(), engines.ExecRunner{}, binary, ws, "main.tex", opts)
	return ws, res, err
}

const smokeDoc = `\documentclass{article}
\begin{document}
\tableofcontents
\section{First}\label{s:first}
See section~\ref{s:first} on page~\pageref{s:first}.
\end{document}
`

func TestRunTexSmoke_Engines(t *testing.T) {
	for _, engine := range []string{"pdflatex", "xelatex", "lualatex"} {
		t.Run(engine, func(t *testing.T) {
			bin := texSmoke(t, engine)
			ws, res, err := smokeRun(t, bin, smokeDoc, TexRunOptions{})
			if err != nil {
				t.Fatalf("RunTex: %v", err)
			}
			if res.Passes < 2 || res.Passes > MaxTexPasses {
				t.Errorf("passes = %d, want 2..3 for a document with a TOC and a reference", res.Passes)
			}
			if strings.Contains(res.Log, "Rerun to get cross-references right") {
				t.Errorf("last pass still asks for a rerun")
			}
			f, err := ws.OpenTexOutput(filepath.Base(res.PDFPath), 0)
			if err != nil {
				t.Fatalf("OpenTexOutput: %v", err)
			}
			head := make([]byte, 5)
			_, _ = io.ReadFull(f, head)
			f.Close()
			if string(head) != "%PDF-" {
				t.Fatalf("PDF starts with %q", head)
			}
			t.Logf("%s: %d passes, sandbox %s, limits %+v", engine, res.Passes, res.SandboxLevel, res.Limits)
		})
	}
}

func TestRunTexSmoke_ParentEnvDoesNotLeak(t *testing.T) {
	bin := texSmoke(t, "pdflatex")
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "luzsecret.tex"), "OUTSIDE-SECRET")
	// E3 and E4: a parent TEXINPUTS would make the outside dir searchable, and a parent
	// TEXMFOUTPUT would let \openout write there.
	t.Setenv("TEXINPUTS", outside+":")
	t.Setenv("TEXMFOUTPUT", outside)
	write := func(target string) string {
		return `\documentclass{article}\begin{document}\newwrite\w\immediate\openout\w=` + target +
			` \immediate\write\w{x}\immediate\closeout\w x\end{document}`
	}
	for _, tc := range []struct {
		name, doc, logWant, mustNotExist string
	}{
		{"TEXMFOUTPUT", write(filepath.Join(outside, "tmfout.txt")), "I can't write on file", filepath.Join(outside, "tmfout.txt")},
		{"parent dir", write("../escaped.txt"), "I can't write on file", "../escaped.txt"},
		{"TEXINPUTS", `\documentclass{article}\begin{document}\input{luzsecret}\end{document}`, "luzsecret", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ws, res, err := smokeRun(t, bin, tc.doc, TexRunOptions{})
			if !errors.Is(err, ErrTexFailed) {
				t.Fatalf("err = %v, want the run to fail", err)
			}
			if !strings.Contains(res.Log, tc.logWant) || strings.Contains(res.Log, "OUTSIDE-SECRET") {
				t.Errorf("log lacks %q or shows the secret:\n%s", tc.logWant, lastLines(res.Log, 20))
			}
			if p := tc.mustNotExist; p != "" {
				if !filepath.IsAbs(p) {
					p = filepath.Join(ws.Dir, p)
				}
				if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("%s was written: %v", p, err)
				}
			}
		})
	}
}

// fillLoop writes 1 KiB lines to fill.out forever.
const fillLoop = `\documentclass{article}
\begin{document}
\newwrite\w\immediate\openout\w=fill.out
\def\kib{xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx}
\def\line{\kib\kib\kib\kib\kib\kib\kib\kib}
\loop\immediate\write\w{\line}\iftrue\repeat
\end{document}
`

func TestRunTexSmoke_FileSizeLimit(t *testing.T) {
	if !engines.TrampolineSupported() {
		t.Skip("no RLIMIT_FSIZE on this platform")
	}
	bin := texSmoke(t, "pdflatex")
	_, _, err := smokeRun(t, bin, fillLoop, TexRunOptions{FileSizeBytes: 4 << 20, PassTimeout: 60 * time.Second})
	if !errors.Is(err, ErrTexFileTooLarge) {
		t.Fatalf("err = %v, want ErrTexFileTooLarge (SIGXFSZ)", err)
	}
}

func TestRunTexSmoke_WriteBudget(t *testing.T) {
	bin := texSmoke(t, "pdflatex")
	_, _, err := smokeRun(t, bin, fillLoop, TexRunOptions{
		WriteBudgetBytes: 8 << 20, FileSizeBytes: 1 << 30, WatchdogInterval: 50 * time.Millisecond, PassTimeout: 60 * time.Second,
	})
	if !errors.Is(err, ErrTexWriteBudget) {
		t.Fatalf("err = %v, want ErrTexWriteBudget", err)
	}
}

func TestRunTexSmoke_Timeout(t *testing.T) {
	bin := texSmoke(t, "pdflatex")
	start := time.Now()
	_, _, err := smokeRun(t, bin, `\documentclass{article}\begin{document}\loop\iftrue\repeat\end{document}`,
		TexRunOptions{PassTimeout: 2 * time.Second})
	if !errors.Is(err, ErrTexTimeout) {
		t.Fatalf("err = %v, want ErrTexTimeout", err)
	}
	if el := time.Since(start); el > 10*time.Second {
		t.Fatalf("took %v", el)
	}
}

func TestRunTexSmoke_OutOfMemory(t *testing.T) {
	if !engines.MemoryLimitSupported() {
		t.Skip("no memory limit on this platform")
	}
	bin := texSmoke(t, "lualatex")
	doc := `\documentclass{article}
\begin{document}
\directlua{local t = {} while true do t[\string#t + 1] = string.rep("x", 1048576) .. \string#t end}
\end{document}
`
	_, _, err := smokeRun(t, bin, doc, TexRunOptions{AddressSpaceBytes: 1 << 30, PassTimeout: 60 * time.Second})
	if !errors.Is(err, ErrTexOutOfMemory) {
		t.Fatalf("err = %v, want ErrTexOutOfMemory", err)
	}
}
