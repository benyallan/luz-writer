package preflight_test

import (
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
	{"lstlisting options spanning lines", "\\begin{lstlisting}[\n", 28_000},
}

func BenchmarkLex_LongVerbLine(b *testing.B) {
	src := strings.Repeat(longLineInputs[0].piece, longLineInputs[0].n)
	b.SetBytes(int64(len(src)))
	for b.Loop() {
		preflight.Lex(src)
	}
}

// bestOf returns the fastest of five lex runs on src; the minimum filters out
// time lost to other load on the machine.
func bestOf(lex func(string) []preflight.Token, src string) time.Duration {
	best := time.Duration(1<<63 - 1)
	for range 5 {
		start := time.Now()
		lex(src)
		best = min(best, time.Since(start))
	}
	return best
}

// TestLex_LongLinesAreLinear guards the LW-114 contract. It checks growth,
// not a wall-clock budget, so a busy machine cannot make it flaky (LW-153):
// for every worst case and both Lex and LexRaw, lexing 4x the input must take
// less than 8x the time (a quadratic lexer takes 16x), unless the full input
// already lexes in under 50 ms. A ratio over the limit is measured again, up to
// three times: other load can hit one of the two sizes only, but a quadratic
// lexer fails every time (LW-291). The only absolute bound is a 3 s backstop,
// far above any linear run even under -race and far below the ~10 s the
// quadratic lexer took.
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
				var full, quarter time.Duration
				for range 3 {
					full = bestOf(m.lex, src)
					if full > 3*time.Second {
						t.Fatalf("%s took %v on %d bytes, want < 3s", m.name, full, len(src))
					}
					if full < 50*time.Millisecond {
						return
					}
					quarter = bestOf(m.lex, strings.Repeat(in.piece, in.n/4))
					if full <= 8*quarter {
						return
					}
				}
				t.Fatalf("%s is not linear: %v on %d bytes but %v on a quarter of them", m.name, full, len(src), quarter)
			})
		}
	}
}
