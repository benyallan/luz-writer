package epub

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite testdata/*.golden from the current output")

var modified = time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("BRT", -3*3600))

func sampleMeta() Metadata {
	return Metadata{
		Title:      `Luz & "Sombra" <1>`,
		Creators:   []string{"Ana O'Neil", "  ", "Bruno <B> & Co"},
		Language:   "pt-BR",
		Identifier: mustIdentifier("01HZX4K9B6Q8V7N2M3P5R7T9W1"),
		Modified:   modified,
	}
}

// buildSample writes a small but complete container and returns its bytes.
func buildSample(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	files := []struct{ href, mt, data, props string }{
		{"nav.xhtml", xhtmlMediaType, "<nav/>", "nav"},
		{"sections/sec-01.xhtml", xhtmlMediaType, "<p>one</p>", ""},
		{"sections/sec-02.xhtml", xhtmlMediaType, "<p>two & more</p>", "  svg   "},
		{"assets/style.css", "text/css", "body{}", ""},
		{"assets/a&b.png", "image/png", "\x89PNG", ""},
		{"assets/fig 1é.jpg", "image/jpeg", "jpg", ""},
	}
	for _, f := range files {
		if err := w.AddFile(f.href, f.mt, []byte(f.data), f.props); err != nil {
			t.Fatalf("AddFile(%q): %v", f.href, err)
		}
	}
	if err := w.Close(sampleMeta(), []string{"sections/sec-01.xhtml", "sections/sec-02.xhtml"}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func readZip(t *testing.T, data []byte) *zip.Reader {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return zr
}

func entry(t *testing.T, zr *zip.Reader, name string) []byte {
	t.Helper()
	f, err := zr.Open(name)
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	defer f.Close()
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNewWriter_MimetypeIsFirstStoredAndBare(t *testing.T) {
	data := buildSample(t)
	zr := readZip(t, data)
	first := zr.File[0]
	if first.Name != "mimetype" || first.Method != zip.Store || len(first.Extra) != 0 {
		t.Fatalf("first entry = %q method %d extra %v; want mimetype, Store, no extra", first.Name, first.Method, first.Extra)
	}
	if first.Flags&0x8 != 0 {
		t.Fatalf("mimetype has a data descriptor (flags %#x)", first.Flags)
	}
	// OCF: the bytes "mimetype" + "application/epub+zip" sit at fixed offsets 30 and 38.
	if got := string(data[30:38]); got != "mimetype" {
		t.Fatalf("local header name = %q", got)
	}
	if got := string(data[38 : 38+len(mimetypeContent)]); got != mimetypeContent {
		t.Fatalf("mimetype content at offset 38 = %q", got)
	}
}

func TestClose_ContainerPointsToPackage(t *testing.T) {
	zr := readZip(t, buildSample(t))
	var c struct {
		Rootfiles []struct {
			FullPath  string `xml:"full-path,attr"`
			MediaType string `xml:"media-type,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := xml.Unmarshal(entry(t, zr, "META-INF/container.xml"), &c); err != nil {
		t.Fatal(err)
	}
	if len(c.Rootfiles) != 1 || c.Rootfiles[0].FullPath != "EPUB/content.opf" || c.Rootfiles[0].MediaType != opfMediaType {
		t.Fatalf("rootfiles = %+v", c.Rootfiles)
	}
	if got := string(entry(t, zr, "EPUB/sections/sec-02.xhtml")); got != "<p>two & more</p>" {
		t.Fatalf("content = %q", got)
	}
	names := []string{}
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	want := []string{"mimetype", "EPUB/nav.xhtml", "EPUB/sections/sec-01.xhtml", "EPUB/sections/sec-02.xhtml",
		"EPUB/assets/style.css", "EPUB/assets/a&b.png", "EPUB/assets/fig 1é.jpg", "EPUB/content.opf", "META-INF/container.xml"}
	if len(names) != len(want) {
		t.Fatalf("entries = %v", names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("entries = %v, want %v", names, want)
		}
	}
}

func TestClose_PackageGolden(t *testing.T) {
	data := buildSample(t)
	got := entry(t, readZip(t, data), "EPUB/content.opf")
	golden := filepath.Join("testdata", "content.opf.golden")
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
		t.Fatalf("content.opf differs from golden:\n%s", got)
	}
	// The escaped document parses back to the original values.
	var pkg struct {
		Title    string   `xml:"metadata>title"`
		Creators []string `xml:"metadata>creator"`
	}
	if err := xml.Unmarshal(got, &pkg); err != nil {
		t.Fatal(err)
	}
	if pkg.Title != sampleMeta().Title || len(pkg.Creators) != 2 || pkg.Creators[1] != "Bruno <B> & Co" {
		t.Fatalf("round trip: %+v", pkg)
	}
	// Deterministic: a second build is byte-identical.
	if again := buildSample(t); !bytes.Equal(again, data) {
		t.Fatal("two builds of the same input differ")
	}
}

func TestAddFile_Rejects(t *testing.T) {
	cases := []struct {
		name, href, mt string
		want           error
	}{
		{"empty", "", "text/css", ErrInvalidHref},
		{"absolute", "/a.css", "text/css", ErrInvalidHref},
		{"parent", "../a.css", "text/css", ErrInvalidHref},
		{"inner parent", "a/../../b.css", "text/css", ErrInvalidHref},
		{"unclean", "a//b.css", "text/css", ErrInvalidHref},
		{"dot", "./a.css", "text/css", ErrInvalidHref},
		{"backslash", `a\b.css`, "text/css", ErrInvalidHref},
		{"fragment", "a.xhtml#x", xhtmlMediaType, ErrInvalidHref},
		{"package document", "content.opf", opfMediaType, ErrInvalidHref},
		{"empty media type", "a.css", " ", ErrInvalidMediaType},
		{"duplicate", "dup.css", "text/css", ErrDuplicateHref},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, err := NewWriter(io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == ErrDuplicateHref {
				if err := w.AddFile(tc.href, tc.mt, nil, ""); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.AddFile(tc.href, tc.mt, nil, ""); !errors.Is(err, tc.want) {
				t.Fatalf("AddFile(%q) = %v, want %v", tc.href, err, tc.want)
			}
		})
	}
}

func TestClose_Rejects(t *testing.T) {
	sec := "s.xhtml"
	cases := []struct {
		name  string
		meta  func(*Metadata)
		nav   bool
		spine []string
		want  error
	}{
		{"empty title", func(m *Metadata) { m.Title = "  " }, true, []string{sec}, ErrInvalidMetadata},
		{"empty language", func(m *Metadata) { m.Language = "" }, true, []string{sec}, ErrInvalidMetadata},
		{"empty identifier", func(m *Metadata) { m.Identifier = "" }, true, []string{sec}, ErrInvalidMetadata},
		{"zero modified", func(m *Metadata) { m.Modified = time.Time{} }, true, []string{sec}, ErrInvalidMetadata},
		{"no nav", nil, false, []string{sec}, ErrInvalidSpine},
		{"empty spine", nil, true, nil, ErrInvalidSpine},
		{"unknown href", nil, true, []string{"missing.xhtml"}, ErrInvalidSpine},
		{"listed twice", nil, true, []string{sec, sec}, ErrInvalidSpine},
		{"not xhtml", nil, true, []string{"style.css"}, ErrInvalidSpine},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, err := NewWriter(io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			navProps := ""
			if tc.nav {
				navProps = "nav"
			}
			for _, f := range []struct{ href, mt, props string }{
				{"nav.xhtml", xhtmlMediaType, navProps}, {sec, xhtmlMediaType, ""}, {"style.css", "text/css", ""},
			} {
				if err := w.AddFile(f.href, f.mt, nil, f.props); err != nil {
					t.Fatal(err)
				}
			}
			meta := sampleMeta()
			if tc.meta != nil {
				tc.meta(&meta)
			}
			if err := w.Close(meta, tc.spine); !errors.Is(err, tc.want) {
				t.Fatalf("Close = %v, want %v", err, tc.want)
			}
			// A failed Close leaves the Writer usable: the same container can still be finished.
			if err := w.Close(sampleMeta(), []string{sec}); err != nil && tc.nav {
				t.Fatalf("Close after a rejected Close: %v", err)
			}
		})
	}
}

func TestWriter_UseAfterClose(t *testing.T) {
	w, err := NewWriter(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.AddFile("nav.xhtml", xhtmlMediaType, nil, "nav"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(sampleMeta(), []string{"nav.xhtml"}); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFile("late.css", "text/css", nil, ""); !errors.Is(err, ErrClosed) {
		t.Fatalf("AddFile after Close = %v", err)
	}
	if err := w.Close(sampleMeta(), []string{"nav.xhtml"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("second Close = %v", err)
	}
}

// LW-236: OCF file-name rules.
func TestAddFile_OCFNames(t *testing.T) {
	rejected := []string{
		"a:b.xhtml", `a"b.css`, "a*b.css", "a<b.css", "a>b.css", "a|b.css", "a?b.css",
		"a\x01b.css", "a\x7fb.css", "a\u0085b.css", "a\ue000b.css", "a\ufdd0b.css", "a\uffffb.css",
		"a\U000e0001b.css", "a\U00100000b.css", "dir./a.css", "a.css.", ".", "a/.", "a\xffb.css",
		"CONTENT.OPF", strings.Repeat("a", 65536), "a/" + strings.Repeat("b", 256),
		"\ufffd.css", "a\ufff0b.css", "a\ufffeb.css", "a\U0001fffeb.css", "a\U0001ffffb.css",
		"a\U000e0000b.css", "a\U000e0100b.css", "a\U000e0fffb.css",
	}
	for _, href := range rejected {
		w, err := NewWriter(io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.AddFile(href, "text/css", nil, ""); !errors.Is(err, ErrInvalidHref) {
			t.Errorf("AddFile(%q) = %v, want ErrInvalidHref", href, err)
		}
	}
	accepted := []string{"assets/fig 1é.jpg", "assets/a&b.png", "sections/sec-01.xhtml", "x/.hidden.css", "a.b/c.css", "a/" + strings.Repeat("b", 255)}
	w, err := NewWriter(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	for _, href := range accepted {
		if err := w.AddFile(href, "text/css", nil, ""); err != nil {
			t.Errorf("AddFile(%q) = %v", href, err)
		}
	}
}

func TestAddFile_CaseAndFolderClashes(t *testing.T) {
	cases := []struct {
		first, second string
		want          error
	}{
		{"Assets/A.png", "assets/a.PNG", ErrDuplicateHref},
		{"assets/caf\u00e9.png", "assets/cafe\u0301.png", ErrDuplicateHref},                // NFC-equivalent
		{"assets/CAF\u00c9.png", "assets/cafe\u0301.png", ErrDuplicateHref},                // and case
		{"stra\u00dfe.css", "STRASSE.css", ErrDuplicateHref},                               // full case folding
		{"\u03b1\u0345\u0313\u0301.css", "\u03b1\u0313\u0301\u0345.css", ErrDuplicateHref}, // ypogegrammeni order: needs the inner NFD
		{"\u212b/x.css", "\u00e5", ErrInvalidHref},                                         // Angstrom sign = å, folder vs file
		{"a", "a/b.css", ErrInvalidHref},
		{"A", "a/b.css", ErrInvalidHref},
		{"a/b.css", "a", ErrInvalidHref},
		{"x/y/z.css", "X/Y", ErrInvalidHref},
	}
	for _, tc := range cases {
		w, err := NewWriter(io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if err := w.AddFile(tc.first, "text/css", nil, ""); err != nil {
			t.Fatal(err)
		}
		if err := w.AddFile(tc.second, "text/css", nil, ""); !errors.Is(err, tc.want) {
			t.Errorf("AddFile(%q) after %q = %v, want %v", tc.second, tc.first, err, tc.want)
		}
	}
	// Siblings and nested folders that do not clash are fine.
	w, _ := NewWriter(io.Discard)
	for _, h := range []string{"a/b.css", "a/c/d.css", "a/c/e.css", "ab.css"} {
		if err := w.AddFile(h, "text/css", nil, ""); err != nil {
			t.Errorf("AddFile(%q) = %v", h, err)
		}
	}
}

func TestClose_RejectedCloseAddsNoEntry(t *testing.T) {
	var buf bytes.Buffer
	w, err := NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.AddFile("nav.xhtml", xhtmlMediaType, []byte("<nav/>"), "nav"); err != nil {
		t.Fatal(err)
	}
	bad := sampleMeta()
	bad.Title = ""
	if err := w.Close(bad, []string{"nav.xhtml"}); !errors.Is(err, ErrInvalidMetadata) {
		t.Fatalf("Close = %v", err)
	}
	if err := w.Close(sampleMeta(), []string{"nav.xhtml"}); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range readZip(t, buf.Bytes()).File {
		names = append(names, f.Name)
	}
	want := []string{"mimetype", "EPUB/nav.xhtml", "EPUB/content.opf", "META-INF/container.xml"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("entries = %v, want %v", names, want)
	}
}

// LW-242: a name whose lowercase form is longer must not panic in the clash message.
func TestAddFile_FolderClashWithGrowingLowercase(t *testing.T) {
	w, err := NewWriter(io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	name := "assets/" + strings.Repeat("\u023a", 8) + ".png"
	if err := w.AddFile(name, "image/png", nil, ""); err != nil {
		t.Fatal(err)
	}
	if err := w.AddFile(name+"/x.png", "image/png", nil, ""); !errors.Is(err, ErrInvalidHref) {
		t.Fatalf("AddFile = %v, want ErrInvalidHref", err)
	}
}

func mustIdentifier(projectID string) string {
	id, err := DefaultIdentifier(projectID)
	if err != nil {
		panic(err)
	}
	return id
}

// LW-247: the default identifier is a urn:uuid with UUID syntax holding the ULID's bytes.
func TestDefaultIdentifier_IsAUUIDOfTheProjectID(t *testing.T) {
	got, err := DefaultIdentifier("01HZX4K9B6Q8V7N2M3P5R7T9W1")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^urn:uuid:[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`).MatchString(got) {
		t.Fatalf("identifier = %q", got)
	}
	for _, bad := range []string{"", "my-project", "01hzx4k9b6q8v7n2m3p5r7t9w1"} {
		if _, err := DefaultIdentifier(bad); !errors.Is(err, ErrInvalidMetadata) {
			t.Errorf("DefaultIdentifier(%q) err = %v", bad, err)
		}
	}
}
