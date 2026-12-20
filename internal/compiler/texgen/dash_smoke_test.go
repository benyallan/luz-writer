package texgen_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/benyallan/luz-writer/internal/compiler/texgen"
)

// TestDashRuns_TeXSmoke compiles EscapeTeX hyphen runs with pdflatex, xelatex and lualatex
// (D-18, LW-199) and checks that a run never breaks across lines, even with
// \exhyphenpenalty=0, and that a heading bookmark keeps the hyphens instead of an en or em
// dash. Opt-in:
//
//	LUZ_TEX_SMOKE=1 go test -run DashRuns_TeXSmoke ./internal/compiler/texgen/
func TestDashRuns_TeXSmoke(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to compile with real TeX engines")
	}
	run2, run3 := texgen.EscapeTeX("10--20"), texgen.EscapeTeX("1990---2000")
	// A one-point wide paragraph breaks at every legal point; \prevgraf counts its lines.
	lines := func(tex string) string {
		return `\setbox0\vbox{\hsize=1pt \exhyphenpenalty=0 \hyphenpenalty=0 \noindent\hskip0pt ` + tex +
			`\par\xdef\luzlines{\the\prevgraf}}\typeout{LUZLINES=\luzlines}` + "\n"
	}
	src := "\\documentclass{article}\n\\usepackage{hyperref}\n\\begin{document}\n" +
		`\section{A ` + run2 + `}` + "\n" + `\section[B ` + run3 + `]{Long}` + "\n" +
		lines(run2) + lines(run3) + "\\end{document}\n"

	for _, engine := range []string{"pdflatex", "xelatex", "lualatex"} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			bin, err := exec.LookPath(engine)
			if err != nil {
				t.Skipf("%s not installed", engine)
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "main.tex"), []byte(src), 0o644); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, "-interaction=nonstopmode", "-halt-on-error", "-no-shell-escape", "main.tex")
			cmd.Dir = dir
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%s: %v\n%s", engine, err, tail(string(out), 40))
			}
			if got := regexp.MustCompile(`LUZLINES=(\d+)`).FindAllStringSubmatch(string(out), -1); len(got) != 2 || got[0][1] != "1" || got[1][1] != "1" {
				t.Errorf("hyphen runs broke across lines: %v (want 1 line each)", got)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "main.out"))
			if err != nil {
				t.Fatal(err)
			}
			marks := bookmarks(t, string(raw))
			want := []string{"A 10--20", "B 1990---2000"}
			if strings.Join(marks, "|") != strings.Join(want, "|") {
				t.Errorf("bookmarks = %q, want %q", marks, want)
			}
		})
	}
}

// bookmarks decodes the titles hyperref writes to main.out as \376\377-prefixed UTF-16BE
// octal strings.
func bookmarks(t *testing.T, out string) []string {
	t.Helper()
	var titles []string
	for _, m := range regexp.MustCompile(`\\376\\377((?:\\[0-7]{3}|[^\\}])*)\}`).FindAllStringSubmatch(out, -1) {
		var bs []byte
		for s := m[1]; s != ""; {
			if s[0] == '\\' {
				var v byte
				for _, c := range s[1:4] {
					v = v*8 + byte(c-'0')
				}
				bs = append(bs, v)
				s = s[4:]
				continue
			}
			bs = append(bs, s[0])
			s = s[1:]
		}
		u := make([]uint16, len(bs)/2)
		for i := range u {
			u[i] = uint16(bs[2*i])<<8 | uint16(bs[2*i+1])
		}
		titles = append(titles, string(utf16.Decode(u)))
	}
	return titles
}
