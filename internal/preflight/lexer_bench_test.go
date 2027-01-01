package preflight_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/preflight"
)

// longLineInputs are one-line (or many-line) sources of about 560 KB that
// made the LW-039 lexer quadratic, or that stress the LW-114 lookaheads:
// every lookahead must consume what it scans. Each is piece repeated n
// times.
var longLineInputs = []struct {
	name  string
	piece string
	n     int
}{
	{"verb", `\verb||`, 80_000},
	{"verb unterminated delimiter search", `\verb|`, 93_334},
	{"begin without closing brace", `\begin{`, 80_000},
	{"lstlisting options without closing bracket", `\begin{lstlisting}[`, 29_474},
	{"minted language without closing brace", `\begin{minted}{`, 37_334},
	{"optional arguments with verb, never closed", `\x[\verb||`, 56_000},
	{"optional arguments with a percent sign", `\x[\verb|%|]`, 46_700},
	{"nested optional arguments", strings.Repeat(`\x[\verb||`, 400) + "]", 138},
	{"inline forms, never closed", `\lstinline[{`, 46_700},
	{"comments before an inline argument", "\\lstinline %\n", 43_100},
	{"comments before an inline language", "\\mintinline[]%\n%\n", 33_000},
	{"comments in inline options, never closed", "\\lstinline[%\n", 46_700},
	{"comments in inline options, closed in a group", strings.Repeat("\\lstinline[{%\n", 300) + "]", 133},
	{"inline forms closed at the end", strings.Repeat(`\url{%`, 700) + "}", 134},
	{"inline forms", `\mintinline{x}|%|`, 33_000},
	{"optional arguments with verb", `\x[\verb|]|]`, 46_700},
	{"lstlisting options spanning lines", "\\begin{lstlisting}[\n", 28_000},
}

func BenchmarkLex_LongVerbLine(b *testing.B) {
	src := strings.Repeat(longLineInputs[0].piece, longLineInputs[0].n)
	b.SetBytes(int64(len(src)))
	for b.Loop() {
		preflight.Lex(src)
	}
}

// timeLex returns how long n lex runs on src take, one after the other.
func timeLex(lex func(string) []preflight.Token, src string, n int) time.Duration {
	start := time.Now()
	for range n {
		lex(src)
	}
	return time.Since(start)
}

// TestLex_LongLinesAreLinear guards the LW-114 contract. It checks growth,
// not a wall-clock budget, so a busy machine cannot make it flaky (LW-153):
// for every worst case and both Lex and LexRaw, lexing the input must take less
// than twice the time of lexing a quarter of it four times (a quadratic lexer
// takes 4x), unless the input already lexes in under 50 ms.
//
// The two sides of the comparison last about as long when the lexer is linear,
// so other load interrupts both alike; a single quarter is so short that it often
// runs without any interruption (LW-317). Each side keeps its fastest time, and
// the rounds go on for up to 10 s, until both have had an undisturbed run. The
// only absolute bound is a 3 s backstop, far above any linear run even under
// -race and far below the ~10 s the quadratic lexer took.
func TestLex_LongLinesAreLinear(t *testing.T) {
	modes := []struct {
		name string
		lex  func(string) []preflight.Token
	}{{"Lex", preflight.Lex}, {"LexRaw", preflight.LexRaw}}
	for _, m := range modes {
		for _, in := range longLineInputs {
			t.Run(m.name+"/"+in.name, func(t *testing.T) {
				src := strings.Repeat(in.piece, in.n)
				if len(src) < 550_000 {
					t.Fatalf("input is %d bytes, want about 560 KB", len(src))
				}
				quarter := strings.Repeat(in.piece, in.n/4)
				full, quarters := time.Duration(math.MaxInt64), time.Duration(math.MaxInt64)
				start := time.Now()
				for round := 1; ; round++ {
					full = min(full, timeLex(m.lex, src, 1))
					if full > 3*time.Second {
						t.Fatalf("%s took %v on %d bytes, want < 3s", m.name, full, len(src))
					}
					if full < 50*time.Millisecond {
						return
					}
					quarters = min(quarters, timeLex(m.lex, quarter, 4))
					if round < 5 {
						continue
					}
					if full <= 2*quarters {
						return
					}
					if time.Since(start) > 10*time.Second {
						t.Fatalf("%s is not linear: %v on %d bytes but %v on a quarter of them, four times",
							m.name, full, len(src), quarters)
					}
				}
			})
		}
	}
}
