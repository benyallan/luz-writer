package preflight_test

import (
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/preflight"
)

// longLineInputs are one-line sources of about 560 KB that made the LW-039
// lexer quadratic: every lookahead scanned to the end of the line (or of
// the file) and then consumed only a few bytes.
var longLineInputs = []struct {
	name string
	src  string
}{
	{"verb", strings.Repeat(`\verb||`, 80_000)},
	{"verb unterminated delimiter search", strings.Repeat(`\verb|`, 93_334)},
	{"begin without closing brace", strings.Repeat(`\begin{`, 80_000)},
	{"inline options without closing bracket", strings.Repeat(`\lstinline[`, 50_910)},
	{"mintinline language without closing brace", strings.Repeat(`\mintinline{`, 46_667)},
}

func BenchmarkLex_LongVerbLine(b *testing.B) {
	src := longLineInputs[0].src
	b.SetBytes(int64(len(src)))
	for b.Loop() {
		preflight.Lex(src)
	}
}

// TestLex_LongLinesAreLinear guards the LW-114 contract: 560 KB of repeated
// `\verb||` on one line (and the other worst cases above) lex in under
// 200 ms. The bound is generous on purpose so the race detector does not
// make it flaky; the quadratic lexer took about 10 s.
func TestLex_LongLinesAreLinear(t *testing.T) {
	for _, in := range longLineInputs {
		t.Run(in.name, func(t *testing.T) {
			if len(in.src) < 550_000 {
				t.Fatalf("input is %d bytes, want about 560 KB", len(in.src))
			}
			start := time.Now()
			toks := preflight.Lex(in.src)
			if d := time.Since(start); d > 200*time.Millisecond {
				t.Fatalf("Lex took %v on %d bytes, want < 200ms", d, len(in.src))
			}
			if len(toks) == 0 {
				t.Fatal("no tokens")
			}
		})
	}
}
