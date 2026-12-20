package epub

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildNav_Golden(t *testing.T) {
	entries := []NavEntry{
		{Title: "Part <I> & more", Href: "sections/sec-01.xhtml", Children: []NavEntry{
			{Title: "Chapter 1", Href: "sections/sec-01.xhtml#ch1", Children: []NavEntry{
				{Title: "Section 1.1", Href: "sections/sec-01.xhtml#s11"},
			}},
		}},
		{Title: "  ", Href: "sections/sec-02.xhtml"},
		{Title: "Heading only", Children: []NavEntry{{Title: "Inside", Href: "sections/sec-03.xhtml"}}},
		{Title: "Dropped heading without links", Children: []NavEntry{{Title: "No link"}}},
	}
	got := BuildNav(entries)
	golden := filepath.Join("testdata", "nav.xhtml.golden")
	if *update {
		if err := os.WriteFile(golden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("nav differs from golden:\n%s", got)
	}
	assertWellFormed(t, got)
	if strings.Contains(string(got), "Dropped") || !strings.Contains(string(got), "Untitled") {
		t.Fatalf("heading handling:\n%s", got)
	}
}

func TestBuildNav_EmptyIsWellFormed(t *testing.T) {
	assertWellFormed(t, BuildNav(nil))
}

func TestStyleCSSIsEmbedded(t *testing.T) {
	if !bytes.Contains(StyleCSS, []byte("scene-break")) {
		t.Fatal("style.css is not embedded")
	}
	// LW-240: most readers show no generated content on an hr.
	if bytes.Contains(StyleCSS, []byte("::after")) {
		t.Error("a scene break relies on generated content")
	}
}
