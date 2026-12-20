package textfold_test

import (
	"testing"

	"github.com/benyallan/luz-writer/internal/platform/textfold"
)

func TestCaselessKey(t *testing.T) {
	t.Parallel()
	for _, p := range [][2]string{{"\u00e9", "E\u0301"}, {"ß", "SS"}, {"Chapter", "CHAPTER"}} {
		if a, b := textfold.CaselessKey(p[0]), textfold.CaselessKey(p[1]); a != b {
			t.Errorf("keys of %q and %q differ: %q, %q", p[0], p[1], a, b)
		}
	}
	// Canonical only: compatibility variants stay distinct.
	if textfold.CaselessKey("\uff21") == textfold.CaselessKey("A") {
		t.Error("fullwidth A and A share a key")
	}
}

func TestDecompose(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"\u1ebf": "e\u0302\u0301", "\uff21": "A", "\ufb01": "fi", "abc": "abc"} {
		if got := textfold.Decompose(in); got != want {
			t.Errorf("Decompose(%q) = %q, want %q", in, got, want)
		}
	}
}
