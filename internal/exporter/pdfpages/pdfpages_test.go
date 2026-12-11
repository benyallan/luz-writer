package pdfpages_test

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/exporter/pdfpages"
)

// The fixtures in testdata were written by the TeX Live 2023 engines from documents of empty
// pages: pdflatex with \pdfobjcompresslevel=0 (classic xref table, PDF 1.4), pdflatex with
// its defaults (xref stream + object streams, PDF 1.5), and lualatex and xelatex (xref
// streams).
var fixtures = []struct {
	file  string
	pages int
}{
	{"pdflatex-classic-1.pdf", 1},
	{"pdflatex-classic-7.pdf", 7},
	{"pdflatex-classic-120.pdf", 120},
	{"pdflatex-xrefstream-1.pdf", 1},
	{"pdflatex-xrefstream-7.pdf", 7},
	{"pdflatex-xrefstream-120.pdf", 120},
	{"lualatex-xrefstream-7.pdf", 7},
	{"xelatex-xrefstream-7.pdf", 7},
}

func TestCountPages_Fixtures(t *testing.T) {
	t.Parallel()
	for _, f := range fixtures {
		t.Run(f.file, func(t *testing.T) {
			t.Parallel()
			n, err := pdfpages.CountPages(filepath.Join("testdata", f.file))
			if err != nil {
				t.Fatalf("CountPages: %v", err)
			}
			if n != f.pages {
				t.Fatalf("CountPages = %d, want %d", n, f.pages)
			}
		})
	}
}

func TestCountPages_NotPDF(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cases := map[string][]byte{
		"text.txt":  []byte("Hello, this is a plain text file.\nIt has a few lines.\n"),
		"empty.pdf": nil,
		"tex.tex":   []byte(`\documentclass{article}\begin{document}x\end{document}`),
		"late-header.pdf": append(bytes.Repeat([]byte{' '}, 2000),
			[]byte("%PDF-1.5\n")...),
	}
	for name, data := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := filepath.Join(dir, name)
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := pdfpages.CountPages(p); !errors.Is(err, pdfpages.ErrNotPDF) {
				t.Fatalf("err = %v, want ErrNotPDF", err)
			}
		})
	}
}

func TestCountPages_NotRegularOrMissing(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if _, err := pdfpages.CountPages(dir); err == nil {
		t.Fatal("a directory must be an error")
	}
	if _, err := pdfpages.CountPages(filepath.Join(dir, "missing.pdf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
}

func TestCountPagesReader_TooLarge(t *testing.T) {
	t.Parallel()
	r := bytes.NewReader([]byte("%PDF-1.4\n"))
	_, err := pdfpages.CountPagesReader(r, pdfpages.MaxFileSize+1)
	if !errors.Is(err, pdfpages.ErrUnsupportedPDF) {
		t.Fatalf("err = %v, want ErrUnsupportedPDF", err)
	}
	if _, err := pdfpages.CountPagesReader(nil, 10); !errors.Is(err, pdfpages.ErrUnsupportedPDF) {
		t.Fatalf("nil reader: err = %v", err)
	}
}

// Every prefix of every fixture is a truncated PDF and must give an error, never a panic or
// a wrong count.
func TestCountPages_TruncatedFixtures(t *testing.T) {
	t.Parallel()
	for _, f := range fixtures {
		t.Run(f.file, func(t *testing.T) {
			t.Parallel()
			data, err := os.ReadFile(filepath.Join("testdata", f.file))
			if err != nil {
				t.Fatal(err)
			}
			step := 1
			if len(data) > 4000 {
				step = 7
			}
			for n := 0; n < len(data); n += step {
				cut := data[:n]
				got, err := pdfpages.CountPagesReader(bytes.NewReader(cut), int64(len(cut)))
				if err == nil && got != f.pages {
					t.Fatalf("truncated at %d: count %d with no error", n, got)
				}
				if err != nil && !errors.Is(err, pdfpages.ErrUnsupportedPDF) && !errors.Is(err, pdfpages.ErrNotPDF) {
					t.Fatalf("truncated at %d: unexpected error %v", n, err)
				}
			}
			// Cutting off the trailer (startxref and %%EOF) is always an error.
			cut := data[:bytes.LastIndex(data, []byte("startxref"))]
			if _, err := pdfpages.CountPagesReader(bytes.NewReader(cut), int64(len(cut))); !errors.Is(err, pdfpages.ErrUnsupportedPDF) {
				t.Fatalf("without startxref: err = %v, want ErrUnsupportedPDF", err)
			}
		})
	}
}

// ---------------------------------------------------------------------------------------
// Synthetic PDFs

// pdfBuilder writes objects numbered from 1 and a classic xref table or xref stream.
type pdfBuilder struct {
	buf     bytes.Buffer
	offsets map[int]int
}

func newBuilder() *pdfBuilder {
	b := &pdfBuilder{offsets: map[int]int{}}
	b.buf.WriteString("%PDF-1.5\n%\xe2\xe3\xcf\xd3\n")
	return b
}

func (b *pdfBuilder) obj(num int, body string) {
	b.offsets[num] = b.buf.Len()
	fmt.Fprintf(&b.buf, "%d 0 obj\n%s\nendobj\n", num, body)
}

func (b *pdfBuilder) streamObj(num int, dict string, data []byte) {
	b.offsets[num] = b.buf.Len()
	fmt.Fprintf(&b.buf, "%d 0 obj\n<< %s /Length %d >>\nstream\n", num, dict, len(data))
	b.buf.Write(data)
	b.buf.WriteString("\nendstream\nendobj\n")
}

// table writes a classic xref table for objects 0..size-1 and the trailer.
func (b *pdfBuilder) table(size int, trailer string) []byte {
	start := b.buf.Len()
	fmt.Fprintf(&b.buf, "xref\n0 %d\n0000000000 65535 f \n", size)
	for i := 1; i < size; i++ {
		if off, ok := b.offsets[i]; ok {
			fmt.Fprintf(&b.buf, "%010d 00000 n \n", off)
		} else {
			b.buf.WriteString("0000000000 65535 f \n")
		}
	}
	fmt.Fprintf(&b.buf, "trailer\n<< /Size %d %s >>\nstartxref\n%d\n%%%%EOF\n", size, trailer, start)
	return b.buf.Bytes()
}

func deflate(data []byte) []byte {
	var z bytes.Buffer
	w := zlib.NewWriter(&z)
	_, _ = w.Write(data)
	_ = w.Close()
	return z.Bytes()
}

// pngUp applies the PNG "Up" predictor (as pdfTeX does) to rows of rowLen bytes.
func pngUp(data []byte, rowLen int) []byte {
	var out []byte
	prev := make([]byte, rowLen)
	for i := 0; i < len(data); i += rowLen {
		row := data[i : i+rowLen]
		out = append(out, 2)
		for j := range row {
			out = append(out, row[j]-prev[j])
		}
		prev = row
	}
	return out
}

// xrefStream writes an xref stream (W [1 4 2], PNG Up predictor) as object num covering
// objects 0..size-1. compressed maps an object number to (object stream, index).
func (b *pdfBuilder) xrefStream(num, size int, compressed map[int][2]int, trailer string) []byte {
	start := b.buf.Len()
	b.offsets[num] = start
	var rows []byte
	for i := 0; i < size; i++ {
		var row [7]byte
		if c, ok := compressed[i]; ok {
			row[0] = 2
			binary.BigEndian.PutUint32(row[1:5], uint32(c[0]))
			binary.BigEndian.PutUint16(row[5:7], uint16(c[1]))
		} else if off, ok := b.offsets[i]; ok {
			row[0] = 1
			binary.BigEndian.PutUint32(row[1:5], uint32(off))
		} else {
			row[5], row[6] = 0xff, 0xff
		}
		rows = append(rows, row[:]...)
	}
	data := deflate(pngUp(rows, 7))
	fmt.Fprintf(&b.buf, "%d 0 obj\n<< /Type /XRef /Size %d /W [1 4 2] /Filter /FlateDecode "+
		"/DecodeParms << /Columns 7 /Predictor 12 >> %s /Length %d >>\nstream\n", num, size, trailer, len(data))
	b.buf.Write(data)
	fmt.Fprintf(&b.buf, "\nendstream\nendobj\nstartxref\n%d\n%%%%EOF\n", start)
	return b.buf.Bytes()
}

// objStm encodes objects (number, body) as an object stream.
func objStm(objs [][2]string) (dict string, data []byte) {
	var head, body strings.Builder
	for _, o := range objs {
		fmt.Fprintf(&head, "%s %d ", o[0], body.Len())
		body.WriteString(o[1])
		body.WriteString("\n")
	}
	first := head.Len()
	return fmt.Sprintf("/Type /ObjStm /N %d /First %d /Filter /FlateDecode", len(objs), first),
		deflate([]byte(head.String() + body.String()))
}

// simpleTree writes catalog 1, pages 2 and n pages 3..n+2 into a classic-xref PDF.
func simpleTree(n int) []byte {
	b := newBuilder()
	b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
	var kids []string
	for i := 0; i < n; i++ {
		kids = append(kids, fmt.Sprintf("%d 0 R", i+3))
	}
	b.obj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	for i := 0; i < n; i++ {
		b.obj(i+3, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] >>")
	}
	return b.table(n+3, "/Root 1 0 R")
}

func count(data []byte) (int, error) {
	return pdfpages.CountPagesReader(bytes.NewReader(data), int64(len(data)))
}

func TestCountPagesReader_Synthetic(t *testing.T) {
	t.Parallel()

	nested := func() []byte {
		b := newBuilder()
		b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		b.obj(2, "<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 3 >>")
		b.obj(3, "<< /Type /Pages /Parent 2 0 R /Kids [5 0 R 6 0 R] /Count 2 >>")
		b.obj(4, "<< /Type /Page /Parent 2 0 R >>")
		b.obj(5, "<< /Type /Page /Parent 3 0 R >>")
		b.obj(6, "<< /Type /Page /Parent 3 0 R >>")
		return b.table(7, "/Root 1 0 R")
	}

	objStream := func() []byte {
		b := newBuilder()
		d, data := objStm([][2]string{
			{"1", "<< /Type /Catalog /Pages 2 0 R >>"},
			{"2", "<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>"},
			{"3", "<< /Type /Page /Parent 2 0 R >>"},
			{"4", "<< /Type /Page /Parent 2 0 R >>"},
		})
		b.streamObj(5, d, data)
		c := map[int][2]int{1: {5, 0}, 2: {5, 1}, 3: {5, 2}, 4: {5, 3}}
		return b.xrefStream(6, 7, c, "/Root 1 0 R")
	}

	// Incremental update: the original file has 1 page; the update appends a second page
	// and a new page tree, with /Prev pointing at the original xref.
	incremental := func() []byte {
		b := newBuilder()
		b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		b.obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
		b.obj(3, "<< /Type /Page /Parent 2 0 R >>")
		firstXref := b.buf.Len()
		b.table(4, "/Root 1 0 R")
		b.obj(2, "<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>")
		b.obj(4, "<< /Type /Page /Parent 2 0 R >>")
		start := b.buf.Len()
		fmt.Fprintf(&b.buf, "xref\n2 1\n%010d 00000 n \n4 1\n%010d 00000 n \n", b.offsets[2], b.offsets[4])
		fmt.Fprintf(&b.buf, "trailer\n<< /Size 5 /Root 1 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n", firstXref, start)
		return b.buf.Bytes()
	}

	// Hybrid file: the classic table lists only the catalog and the page tree; the pages
	// live in an object stream listed by the /XRefStm stream.
	hybrid := func() []byte {
		b := newBuilder()
		b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		b.obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
		d, data := objStm([][2]string{{"3", "<< /Type /Page /Parent 2 0 R >>"}})
		b.streamObj(4, d, data)
		// The xref stream for the hybrid section covers object 3 only.
		var rows []byte
		rows = append(rows, 2, 0, 0, 0, 4, 0, 0)
		xs := deflate(pngUp(rows, 7))
		xsOff := b.buf.Len()
		fmt.Fprintf(&b.buf, "5 0 obj\n<< /Type /XRef /Size 6 /Index [3 1] /W [1 4 2] /Filter [/FlateDecode] "+
			"/DecodeParms [<< /Columns 7 /Predictor 12 >>] /Length %d >>\nstream\n", len(xs))
		b.buf.Write(xs)
		b.buf.WriteString("\nendstream\nendobj\n")
		start := b.buf.Len()
		fmt.Fprintf(&b.buf, "xref\n0 3\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n4 1\n%010d 00000 n \n",
			b.offsets[1], b.offsets[2], b.offsets[4])
		fmt.Fprintf(&b.buf, "trailer\n<< /Size 6 /Root 1 0 R /XRefStm %d >>\nstartxref\n%d\n%%%%EOF\n", xsOff, start)
		return b.buf.Bytes()
	}

	indirectCount := func() []byte {
		b := newBuilder()
		b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		b.obj(2, "<< /Type /Pages /Kids 4 0 R /Count 5 0 R >>")
		b.obj(3, "<< /Type /Page /Parent 2 0 R >>")
		b.obj(4, "[3 0 R]")
		b.obj(5, "1")
		return b.table(6, "/Root 1 0 R")
	}

	tests := []struct {
		name string
		data []byte
		want int
	}{
		{"flat-1", simpleTree(1), 1},
		{"flat-0", simpleTree(0), 0},
		{"flat-300", simpleTree(300), 300},
		{"nested", nested(), 3},
		{"object-stream", objStream(), 2},
		{"incremental-update", incremental(), 2},
		{"hybrid-xrefstm", hybrid(), 1},
		{"indirect-kids-and-count", indirectCount(), 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			n, err := count(tc.data)
			if err != nil {
				t.Fatalf("CountPagesReader: %v", err)
			}
			if n != tc.want {
				t.Fatalf("CountPagesReader = %d, want %d", n, tc.want)
			}
		})
	}
}

// Hostile inputs: every one must end quickly in ErrUnsupportedPDF.
func TestCountPagesReader_Hostile(t *testing.T) {
	t.Parallel()

	tree := func(pages string, extra ...string) []byte {
		b := newBuilder()
		b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		b.obj(2, pages)
		for i, e := range extra {
			b.obj(i+3, e)
		}
		return b.table(3+len(extra), "/Root 1 0 R")
	}

	deep := func(levels int) []byte {
		b := newBuilder()
		b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		for i := 0; i < levels; i++ {
			b.obj(i+2, fmt.Sprintf("<< /Type /Pages /Kids [%d 0 R] /Count 1 >>", i+3))
		}
		b.obj(levels+2, "<< /Type /Page >>")
		return b.table(levels+3, "/Root 1 0 R")
	}

	prevLoop := func() []byte {
		b := newBuilder()
		b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		b.obj(2, "<< /Type /Pages /Kids [] /Count 0 >>")
		start := b.buf.Len()
		fmt.Fprintf(&b.buf, "xref\n0 3\n0000000000 65535 f \n%010d 00000 n \n%010d 00000 n \n", b.offsets[1], b.offsets[2])
		fmt.Fprintf(&b.buf, "trailer\n<< /Size 3 /Root 1 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n", start, start)
		return b.buf.Bytes()
	}

	bomb := func() []byte {
		b := newBuilder()
		b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		b.obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
		// A zlib stream that inflates to 64 MiB of zeros, posing as the object stream.
		z := deflate(make([]byte, 64<<20))
		b.streamObj(4, "/Type /ObjStm /N 1 /First 4 /Filter /FlateDecode", z)
		return b.xrefStream(5, 6, map[int][2]int{3: {4, 0}}, "/Root 1 0 R")
	}

	objStmSelf := func() []byte {
		b := newBuilder()
		b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
		b.obj(2, "<< /Type /Pages /Kids [3 0 R] /Count 1 >>")
		// Object stream 4's /Length lives inside object stream 4.
		b.offsets[4] = b.buf.Len()
		b.buf.WriteString("4 0 obj\n<< /Type /ObjStm /N 1 /First 4 /Length 6 0 R >>\nstream\n3 0 << >>\nendstream\nendobj\n")
		return b.xrefStream(5, 7, map[int][2]int{3: {4, 0}, 6: {4, 1}}, "/Root 1 0 R")
	}

	nestedArrays := tree("<< /Type /Pages /Kids [3 0 R] /Count 1 /X " + strings.Repeat("[", 10000) + " >>")

	tests := []struct {
		name string
		data []byte
	}{
		{"cyclic-kids-self", tree("<< /Type /Pages /Kids [2 0 R] /Count 1 >>")},
		{"cyclic-kids-mutual", tree("<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
			"<< /Type /Pages /Kids [2 0 R] /Count 1 >>")},
		{"same-page-twice", tree("<< /Type /Pages /Kids [3 0 R 3 0 R] /Count 2 >>", "<< /Type /Page >>")},
		{"huge-count", tree("<< /Type /Pages /Kids [3 0 R] /Count 999999999999 >>", "<< /Type /Page >>")},
		{"overflow-count", tree("<< /Type /Pages /Kids [3 0 R] /Count 99999999999999999999999 >>", "<< /Type /Page >>")},
		{"negative-count", tree("<< /Type /Pages /Kids [] /Count -1 >>")},
		{"count-mismatch", tree("<< /Type /Pages /Kids [3 0 R] /Count 2 >>", "<< /Type /Page >>")},
		{"missing-count", tree("<< /Type /Pages /Kids [3 0 R] >>", "<< /Type /Page >>")},
		{"direct-kid", tree("<< /Type /Pages /Kids [<< /Type /Page >>] /Count 1 >>")},
		{"missing-kid", tree("<< /Type /Pages /Kids [9 0 R] /Count 1 >>")},
		{"kids-not-array", tree("<< /Type /Pages /Kids 5 /Count 1 >>")},
		{"wrong-type", tree("<< /Type /Font /Kids [] /Count 0 >>")},
		{"pages-is-page", tree("<< /Type /Page >>")},
		{"too-deep", deep(100)},
		{"encrypted", func() []byte {
			b := newBuilder()
			b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
			b.obj(2, "<< /Type /Pages /Kids [] /Count 0 >>")
			b.obj(3, "<< /Filter /Standard /V 2 >>")
			return b.table(4, "/Root 1 0 R /Encrypt 3 0 R")
		}()},
		{"no-root", func() []byte {
			b := newBuilder()
			b.obj(1, "<< /Type /Catalog /Pages 2 0 R >>")
			return b.table(2, "")
		}()},
		{"prev-loop", prevLoop()},
		{"startxref-out-of-range", []byte("%PDF-1.4\ntrailer << /Root 1 0 R >>\nstartxref\n99999999\n%%EOF\n")},
		{"startxref-not-number", []byte("%PDF-1.4\nstartxref\nabc\n%%EOF\n")},
		{"no-startxref", []byte("%PDF-1.4\n1 0 obj << >> endobj\n")},
		{"nested-arrays", nestedArrays},
		{"inflate-bomb", bomb()},
		{"objstm-own-length", objStmSelf()},
		{"unclosed-dict", []byte("%PDF-1.4\n" + "xref\n0 1\n0000000000 65535 f \ntrailer\n<< /Root 1 0 R\nstartxref\n9\n%%EOF\n")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			n, err := count(tc.data)
			if !errors.Is(err, pdfpages.ErrUnsupportedPDF) {
				t.Fatalf("CountPagesReader = %d, %v; want ErrUnsupportedPDF", n, err)
			}
			t.Logf("%v", err)
			if d := time.Since(start); d > 5*time.Second {
				t.Fatalf("took %v", d)
			}
		})
	}
}

// ---------------------------------------------------------------------------------------
// Fuzzing

func FuzzCountPages(f *testing.F) {
	for _, fx := range fixtures {
		data, err := os.ReadFile(filepath.Join("testdata", fx.file))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data)
	}
	f.Add(simpleTree(3))
	f.Add([]byte("%PDF-1.4\n"))
	f.Add([]byte("%PDF-1.7\nxref\n0 1\n0000000000 65535 f \ntrailer\n<< /Root 1 0 R >>\nstartxref\n9\n%%EOF\n"))
	f.Add([]byte("not a pdf"))
	f.Fuzz(func(t *testing.T, data []byte) {
		n, err := count(data)
		if err == nil && (n < 0 || n > pdfpages.MaxPages) {
			t.Fatalf("count %d out of range", n)
		}
		if err != nil && !errors.Is(err, pdfpages.ErrUnsupportedPDF) && !errors.Is(err, pdfpages.ErrNotPDF) {
			t.Fatalf("unexpected error type: %v", err)
		}
	})
}

// ---------------------------------------------------------------------------------------
// Real engines (opt-in: LUZ_TEX_SMOKE=1)

var pdfinfoPages = regexp.MustCompile(`(?m)^Pages:\s+(\d+)\s*$`)

func TestCountPagesSmoke_Engines(t *testing.T) {
	if os.Getenv("LUZ_TEX_SMOKE") != "1" {
		t.Skip("set LUZ_TEX_SMOKE=1 to run the real TeX engines")
	}
	pdfinfo, _ := exec.LookPath("pdfinfo")
	for _, engine := range []string{"pdflatex", "xelatex", "lualatex"} {
		for _, pages := range []int{1, 7, 120} {
			t.Run(fmt.Sprintf("%s-%d", engine, pages), func(t *testing.T) {
				bin, err := exec.LookPath(engine)
				if err != nil {
					t.Skipf("%s not installed", engine)
				}
				dir := t.TempDir()
				// Real text, a font and a TOC, so the PDF carries content streams and fonts.
				doc := fmt.Sprintf(`\documentclass{article}
\begin{document}
\tableofcontents
\count255=1
\loop\ifnum\count255<%d \section{S\the\count255}Text \the\count255.\newpage\advance\count255 by 1 \repeat
\section{Last}End.
\end{document}
`, pages)
				if err := os.WriteFile(filepath.Join(dir, "main.tex"), []byte(doc), 0o600); err != nil {
					t.Fatal(err)
				}
				cmd := exec.Command(bin, "-no-shell-escape", "-interaction=nonstopmode", "-halt-on-error", "main.tex")
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s", engine, err, out)
				}
				pdf := filepath.Join(dir, "main.pdf")
				n, err := pdfpages.CountPages(pdf)
				if err != nil {
					t.Fatalf("CountPages: %v", err)
				}
				if n != pages {
					t.Errorf("CountPages = %d, want %d", n, pages)
				}
				if pdfinfo != "" {
					out, err := exec.Command(pdfinfo, pdf).Output()
					if err != nil {
						t.Fatalf("pdfinfo: %v", err)
					}
					m := pdfinfoPages.FindSubmatch(out)
					if m == nil {
						t.Fatalf("pdfinfo printed no page count:\n%s", out)
					}
					want, _ := strconv.Atoi(string(m[1]))
					if n != want {
						t.Errorf("CountPages = %d, pdfinfo = %d", n, want)
					}
					t.Logf("%s %d pages: CountPages=%d pdfinfo=%d", engine, pages, n, want)
				}
			})
		}
	}
}
