package workspace_test

import (
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

func TestSlugify(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in, want string
	}{
		{"Livro I — Gênesis", "livro-i-genesis"},
		{"Capítulo 1", "capitulo-1"},
		{"Ação e Reação", "acao-e-reacao"},
		{"  --Hello,   World!--  ", "hello-world"},
		{"Straße", "strasse"},
		{"Æsop & Œuvre", "aesop-oeuvre"},
		{"Łódź Ørsted Þór", "lodz-orsted-thor"},
		{"ÉLAN VITAL", "elan-vital"},
		{"Gática", "gatica"}, // decomposed accent (NFD)
		{"d'água", "d-agua"},
		{"Cena 1.1", "cena-1-1"},
		{"snake_case_title", "snake-case-title"},
		{"already-kebab", "already-kebab"},
		{"", "untitled"},
		{"   ", "untitled"},
		{"—!?", "untitled"},
		{"日本語", "untitled"},
		{"日本 2", "2"},
	}
	for _, tc := range cases {
		if got := workspace.Slugify(tc.in); got != tc.want {
			t.Errorf("Slugify(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSlugify_MaxLength(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 70)
	if got := workspace.Slugify(long); got != strings.Repeat("a", 64) {
		t.Fatalf("got %q (len %d)", got, len(got))
	}
	// The cut lands right after a separator: no trailing dash survives.
	title := strings.Repeat("b", 63) + " c"
	if got := workspace.Slugify(title); got != strings.Repeat("b", 63) {
		t.Fatalf("got %q", got)
	}
	// Multi-byte folds count after folding (ß -> ss).
	if got := workspace.Slugify(strings.Repeat("ß", 40)); len(got) != 64 {
		t.Fatalf("len = %d", len(got))
	}
}

func TestSlugify_Deterministic(t *testing.T) {
	t.Parallel()
	in := "Livro I — Gênesis"
	first := workspace.Slugify(in)
	for i := 0; i < 100; i++ {
		if got := workspace.Slugify(in); got != first {
			t.Fatalf("run %d: %q != %q", i, got, first)
		}
	}
}

func TestUniqueSlug(t *testing.T) {
	t.Parallel()
	taken := map[string]bool{}
	var got []string
	for i := 0; i < 4; i++ {
		s := workspace.UniqueSlug("genesis", taken)
		taken[s] = true
		got = append(got, s)
	}
	want := []string{"genesis", "genesis-2", "genesis-3", "genesis-4"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestUniqueSlug_FillsGapAndNilMap(t *testing.T) {
	t.Parallel()
	if got := workspace.UniqueSlug("x", nil); got != "x" {
		t.Fatalf("nil map: got %q", got)
	}
	taken := map[string]bool{"x": true, "x-2": true, "x-4": true, "x-3": false}
	if got := workspace.UniqueSlug("x", taken); got != "x-3" {
		t.Fatalf("got %q, want x-3", got)
	}
	if taken["x-3"] {
		t.Fatal("UniqueSlug must not write to taken")
	}
}

func TestUniqueSlug_KeepsMaxLength(t *testing.T) {
	t.Parallel()
	base := strings.Repeat("a", 62) + "-b"
	taken := map[string]bool{base: true}
	got := workspace.UniqueSlug(base, taken)
	if want := strings.Repeat("a", 62) + "-2"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if len(got) > workspace.MaxSlugLength {
		t.Fatalf("len = %d", len(got))
	}
}

// LW-122: folding beyond Latin Extended-A, and decimal digits of any script.
func TestSlugify_ExtendedFolding(t *testing.T) {
	t.Parallel()
	cases := []struct{ in, want string }{
		{"Tiếng Việt", "tieng-viet"},
		{"ǅemal", "dzemal"},
		{"ǄEMAL", "dzemal"},
		{"ＡＢＣ", "abc"},
		{"Ｂｏｏｋ　１", "book-1"},
		{"Capítulo ٣", "capitulo-3"},
		{"Part ۴۵", "part-45"},
		{"Chapter १०", "chapter-10"},
		{"𝟗 Lives", "9-lives"},
		{"𝟡𝟬 (later runs)", "90-later-runs"},
		{"x²", "x2"},
		{"ﬁnal", "final"},
		{"℡ list", "tel-list"}, // decomposes to uppercase TEL
		{"a½b", "a-b"},         // one unfoldable piece (the fraction slash) makes the rune a separator
		{"Ơn Ưu", "on-uu"},
		{"日本語", "untitled"},
		{"Œuvre ð ł ø ß", "oeuvre-d-l-o-ss"},
	}
	for _, c := range cases {
		if got := workspace.Slugify(c.in); got != c.want {
			t.Errorf("Slugify(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// LW-122: every slug stays within [a-z0-9-], at most MaxSlugLength bytes, for every rune of
// the Basic Multilingual Plane and the mathematical digits.
func TestSlugify_OutputAlphabet(t *testing.T) {
	t.Parallel()
	check := func(r rune) {
		s := workspace.Slugify("a" + string(r) + "b")
		if len(s) > workspace.MaxSlugLength {
			t.Fatalf("Slugify(%U) too long: %q", r, s)
		}
		for _, c := range s {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				t.Fatalf("Slugify(%U) = %q has %q", r, s, c)
			}
		}
	}
	for r := rune(0); r < 0x10000; r++ {
		check(r)
	}
	for r := rune(0x1D7CE); r <= 0x1D7FF; r++ {
		check(r)
	}
}
