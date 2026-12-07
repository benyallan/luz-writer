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

// bestOf returns the fastest of three Lex runs on src.
func bestOf(src string) time.Duration {
	best := time.Duration(1<<63 - 1)
	for range 3 {
		start := time.Now()
		preflight.Lex(src)
		best = min(best, time.Since(start))
	}
	return best
}

// TestLex_LongLinesAreLinear guards the LW-114 contract: 560 KB of repeated
// `\verb||` on one line lexes in under 200 ms (the quadratic lexer took
// about 10 s). The bound is generous so the race detector does not make it
// flaky. For every worst case, lexing 4x the input must take less than 8x
// the time (a quadratic lexer takes 16x), unless the full input already
// lexes in under 50 ms.
func TestLex_LongLinesAreLinear(t *testing.T) {
	for i, in := range longLineInputs {
		t.Run(in.name, func(t *testing.T) {
			src := strings.Repeat(in.piece, in.n)
			if len(src) < 550_000 {
				t.Fatalf("input is %d bytes, want about 560 KB", len(src))
			}
			full := bestOf(src)
			if i == 0 && full > 200*time.Millisecond {
				t.Fatalf("Lex took %v on %d bytes, want < 200ms", full, len(src))
			}
			if full < 50*time.Millisecond {
				return
			}
			quarter := bestOf(strings.Repeat(in.piece, in.n/4))
			if full > 8*quarter {
				t.Fatalf("Lex is not linear: %v on %d bytes but %v on a quarter of them", full, len(src), quarter)
			}
		})
	}
}
