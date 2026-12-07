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
