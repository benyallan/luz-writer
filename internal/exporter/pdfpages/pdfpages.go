// Package pdfpages counts the pages of a PDF file in pure Go (ADR-0001 §4, D-09).
//
// The input is a PDF written by a TeX engine (pdfTeX, LuaTeX or xdvipdfmx) from untrusted
// user content, so the parser treats every byte as hostile. It supports exactly what those
// engines write: a classic xref table or a PDF 1.5 cross-reference stream (FlateDecode with
// an optional PNG predictor), the /Prev chain of incremental updates, hybrid /XRefStm files,
// and objects stored in object streams. Encrypted files and anything else are rejected with
// an error. Input size, nesting depth, object counts, decompressed bytes and total bytes read
// are all bounded, so a crafted file ends in an error, never in a hang or a panic.
//
// The page count is the number of leaf /Page objects reached by walking the page tree from
// /Root /Pages. Every /Pages node's /Count must match the leaves below it, a node may appear
// only once in the tree, and the tree depth is bounded, so cyclic /Kids and a lying /Count
// are errors.
package pdfpages

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
)

var (
	// ErrNotPDF is returned when the input does not start with a PDF header.
	ErrNotPDF = errors.New("pdfpages: not a PDF file")
	// ErrUnsupportedPDF is returned when the input has a PDF header but cannot be read:
	// it is malformed or truncated, encrypted, uses a feature outside the supported set,
	// or exceeds a resource limit. The wrapped message says which.
	ErrUnsupportedPDF = errors.New("pdfpages: unsupported or malformed PDF")
)

// Resource limits. They are far above anything a TeX engine writes for a book and keep a
// crafted file bounded in time and memory.
const (
	// MaxFileSize is the largest PDF accepted.
	MaxFileSize int64 = 2 << 30
	// MaxPages is the largest page count accepted.
	MaxPages = 1 << 20

	headerWindow   = 1024     // the header must start within the first KiB
	tailWindow     = 2048     // startxref must be within the last 2 KiB
	initialWindow  = 1024     // first read when parsing an object at an offset
	maxObjectBytes = 16 << 20 // largest single object (dictionary/array) parsed from the file
	maxReadBudget  = 2 << 30  // total bytes read through ReaderAt in one call
	maxStreamRaw   = 64 << 20 // largest encoded xref/object stream
	maxStreamOut   = 32 << 20 // largest decoded xref/object stream
	maxInflated    = 256 << 20
	maxXrefEntries = 1 << 22 // entries across all xref sections
	maxXrefChain   = 256     // xref sections in the /Prev chain
	maxNesting     = 64      // array/dictionary nesting depth
	maxTreeDepth   = 64      // page tree depth
	maxTreeNodes   = MaxPages + MaxPages/2
	maxResolves    = 1 << 22 // indirect object resolutions
	maxObjStms     = 1 << 14 // distinct object streams decoded
	maxObjStmN     = 1 << 20 // objects declared in one object stream
)

// CountPages returns the number of pages of the PDF file at path.
func CountPages(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !fi.Mode().IsRegular() {
		return 0, fmt.Errorf("%w: %s is not a regular file", ErrNotPDF, path)
	}
	return CountPagesReader(f, fi.Size())
}

// CountPagesReader returns the number of pages of the PDF of the given size read from r.
func CountPagesReader(r io.ReaderAt, size int64) (n int, err error) {
	if r == nil || size < 0 {
		return 0, fmt.Errorf("%w: invalid reader", ErrUnsupportedPDF)
	}
	if size > MaxFileSize {
		return 0, fmt.Errorf("%w: file is larger than %d bytes", ErrUnsupportedPDF, MaxFileSize)
	}
	// The parser checks every bound itself; this is a last line of defence so that a
	// missed case still ends in an error rather than crashing the host process.
	defer func() {
		if p := recover(); p != nil {
			n, err = 0, fmt.Errorf("%w: internal parser error: %v", ErrUnsupportedPDF, p)
		}
	}()
	d := &doc{r: r, size: size, xref: map[int]xrefEntry{}, objstms: map[int]*objStm{}}
	if err := d.checkHeader(); err != nil {
		return 0, err
	}
	if err := d.loadXref(); err != nil {
		return 0, err
	}
	return d.countPages()
}

func malformed(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrUnsupportedPDF}, args...)...)
}

// ---------------------------------------------------------------------------------------
// Object model

type name string

type ref struct{ num, gen int }

type pdfString []byte

type keyword string

type dict map[name]any

type stream struct {
	dict    dict
	dataOff int64 // absolute offset of the first data byte
}

// ---------------------------------------------------------------------------------------
// Document and cross-reference table

type xrefEntry struct {
	kind   byte  // 0 free, 1 in file, 2 in object stream
	offset int64 // kind 1: byte offset; kind 2: object stream number
	index  int   // kind 2: index inside the object stream; kind 1: generation
}

type objStm struct {
	data  []byte
	first int
	nums  []int
	offs  []int
}

type doc struct {
	r        io.ReaderAt
	size     int64
	read     int64 // bytes read so far (budget maxReadBudget)
	inflated int64 // bytes decompressed so far (budget maxInflated)
	resolves int
	xref     map[int]xrefEntry
	entries  int
	trailer  dict // newest trailer
	objstms  map[int]*objStm
	resolve1 map[int]bool // object numbers being resolved (guards /Length loops)
}

func (d *doc) readAt(off int64, n int) ([]byte, error) {
	if off < 0 || off > d.size {
		return nil, malformed("offset %d outside the file", off)
	}
	if rem := d.size - off; int64(n) > rem {
		n = int(rem)
	}
	if d.read+int64(n) > maxReadBudget {
		return nil, malformed("read budget exceeded")
	}
	d.read += int64(n)
	buf := make([]byte, n)
	m, err := d.r.ReadAt(buf, off)
	if m < n {
		if err == nil || err == io.EOF {
			return nil, malformed("short read at offset %d", off)
		}
		return nil, err
	}
	return buf, nil
}

func (d *doc) checkHeader() error {
	buf, err := d.readAt(0, headerWindow)
	if err != nil {
		if errors.Is(err, ErrUnsupportedPDF) {
			return ErrNotPDF
		}
		return err
	}
	if !bytes.Contains(buf, []byte("%PDF-")) {
		return ErrNotPDF
	}
	return nil
}

func (d *doc) loadXref() error {
	tailOff := d.size - tailWindow
	if tailOff < 0 {
		tailOff = 0
	}
	tail, err := d.readAt(tailOff, tailWindow)
	if err != nil {
		return err
	}
	i := bytes.LastIndex(tail, []byte("startxref"))
	if i < 0 {
		return malformed("startxref not found (truncated file?)")
	}
	p := &parser{buf: tail, pos: i + len("startxref"), eof: true}
	tok, err := p.token()
	if err != nil {
		return err
	}
	off, ok := tok.(int64)
	if !ok {
		return malformed("startxref is not followed by an offset")
	}
	seen := map[int64]bool{}
	for n := 0; ; n++ {
		if n >= maxXrefChain {
			return malformed("xref /Prev chain longer than %d", maxXrefChain)
		}
		if seen[off] {
			return malformed("xref /Prev chain loops at offset %d", off)
		}
		seen[off] = true
		trailer, err := d.loadSection(off, true)
		if err != nil {
			return err
		}
		if d.trailer == nil {
			d.trailer = trailer
		}
		if _, enc := trailer["Encrypt"]; enc {
			return malformed("encrypted PDF")
		}
		prev, has := trailer["Prev"]
		if !has {
			break
		}
		po, ok := prev.(int64)
		if !ok {
			return malformed("/Prev is not an integer")
		}
		off = po
	}
	return nil
}

// loadSection reads the xref section (table or stream) at off and returns its trailer.
// For a classic table with /XRefStm (hybrid file) the stream's entries are loaded too.
func (d *doc) loadSection(off int64, allowHybrid bool) (dict, error) {
	if off < 0 || off >= d.size {
		return nil, malformed("xref offset %d outside the file", off)
	}
	head, err := d.readAt(off, 4)
	if err != nil {
		return nil, err
	}
	if string(head) == "xref" {
		trailer, err := d.loadTable(off)
		if err != nil {
			return nil, err
		}
		if xs, ok := trailer["XRefStm"]; ok && allowHybrid {
			xo, ok := xs.(int64)
			if !ok {
				return nil, malformed("/XRefStm is not an integer")
			}
			if _, err := d.loadSection(xo, false); err != nil {
				return nil, err
			}
		}
		return trailer, nil
	}
	return d.loadXrefStream(off)
}

func (d *doc) addEntry(num int, e xrefEntry) error {
	d.entries++
	if d.entries > maxXrefEntries {
		return malformed("more than %d xref entries", maxXrefEntries)
	}
	if _, ok := d.xref[num]; !ok { // newer sections are read first and win
		d.xref[num] = e
	}
	return nil
}

func (d *doc) loadTable(off int64) (dict, error) {
	var trailer dict
	err := d.parseAt(off, func(p *parser) error {
		p.pos += len("xref")
		for {
			tok, err := p.token()
			if err != nil {
				return err
			}
			if tok == keyword("trailer") {
				obj, err := p.object(0)
				if err != nil {
					return err
				}
				t, ok := obj.(dict)
				if !ok {
					return malformed("trailer is not a dictionary")
				}
				trailer = t
				return nil
			}
			start, ok1 := tok.(int64)
			cnt, err := p.token()
			if err != nil {
				return err
			}
			count, ok2 := cnt.(int64)
			if !ok1 || !ok2 || start < 0 || count < 0 || start > maxXrefEntries || count > maxXrefEntries {
				return malformed("bad xref subsection header")
			}
			for k := int64(0); k < count; k++ {
				o, err := p.token()
				if err != nil {
					return err
				}
				g, err := p.token()
				if err != nil {
					return err
				}
				t, err := p.token()
				if err != nil {
					return err
				}
				eo, ok1 := o.(int64)
				eg, ok2 := g.(int64)
				if !ok1 || !ok2 || eo < 0 || eg < 0 || eg > 65535 {
					return malformed("bad xref entry")
				}
				var e xrefEntry
				switch t {
				case keyword("n"):
					e = xrefEntry{kind: 1, offset: eo, index: int(eg)}
				case keyword("f"):
					e = xrefEntry{kind: 0}
				default:
					return malformed("bad xref entry type")
				}
				if err := d.addEntry(int(start+k), e); err != nil {
					return err
				}
			}
		}
	})
	return trailer, err
}

func (d *doc) loadXrefStream(off int64) (dict, error) {
	obj, err := d.indirectAt(off, -1, -1)
	if err != nil {
		return nil, err
	}
	s, ok := obj.(stream)
	if !ok || s.dict["Type"] != name("XRef") {
		return nil, malformed("no xref table or xref stream at offset %d", off)
	}
	data, err := d.streamData(s)
	if err != nil {
		return nil, err
	}
	wArr, ok := s.dict["W"].([]any)
	if !ok || len(wArr) != 3 {
		return nil, malformed("xref stream /W must have 3 entries")
	}
	var w [3]int
	rowLen := 0
	for i, v := range wArr {
		n, ok := v.(int64)
		if !ok || n < 0 || n > 8 {
			return nil, malformed("bad xref stream /W")
		}
		w[i] = int(n)
		rowLen += int(n)
	}
	if rowLen == 0 {
		return nil, malformed("bad xref stream /W")
	}
	sizeV, ok := s.dict["Size"].(int64)
	if !ok || sizeV < 0 || sizeV > maxXrefEntries {
		return nil, malformed("bad xref stream /Size")
	}
	index := []any{int64(0), sizeV}
	if v, has := s.dict["Index"]; has {
		arr, ok := v.([]any)
		if !ok || len(arr)%2 != 0 {
			return nil, malformed("bad xref stream /Index")
		}
		index = arr
	}
	pos := 0
	for i := 0; i < len(index); i += 2 {
		start, ok1 := index[i].(int64)
		count, ok2 := index[i+1].(int64)
		if !ok1 || !ok2 || start < 0 || count < 0 || start > maxXrefEntries || count > maxXrefEntries {
			return nil, malformed("bad xref stream /Index")
		}
		for k := int64(0); k < count; k++ {
			if pos+rowLen > len(data) {
				return nil, malformed("xref stream data too short")
			}
			var f [3]int64
			for j := 0; j < 3; j++ {
				var v int64
				for b := 0; b < w[j]; b++ {
					if v > (1<<55)-1 {
						return nil, malformed("xref stream field overflow")
					}
					v = v<<8 | int64(data[pos])
					pos++
				}
				f[j] = v
			}
			if w[0] == 0 {
				f[0] = 1 // type defaults to 1 when its width is zero
			}
			var e xrefEntry
			switch f[0] {
			case 0:
				e = xrefEntry{kind: 0}
			case 1:
				e = xrefEntry{kind: 1, offset: f[1], index: int(f[2] & 0xffff)}
			case 2:
				if f[1] > maxXrefEntries || f[2] > maxObjStmN {
					return nil, malformed("bad compressed xref entry")
				}
				e = xrefEntry{kind: 2, offset: f[1], index: int(f[2])}
			default:
				continue // unknown types are treated as null references (PDF 32000 §7.5.8.3)
			}
			if err := d.addEntry(int(start+k), e); err != nil {
				return nil, err
			}
		}
	}
	return s.dict, nil
}

// ---------------------------------------------------------------------------------------
// Object resolution

// parseAt runs fn on a parser positioned at off, growing the read window when fn runs out of
// bytes before the end of the file.
func (d *doc) parseAt(off int64, fn func(p *parser) error) error {
	window := initialWindow
	for {
		buf, err := d.readAt(off, window)
		if err != nil {
			return err
		}
		atEOF := off+int64(len(buf)) >= d.size
		p := &parser{buf: buf, eof: atEOF, base: off}
		err = fn(p)
		if !errors.Is(err, errNeedMore) {
			return err
		}
		if atEOF {
			return malformed("unexpected end of file (truncated?)")
		}
		if window >= maxObjectBytes {
			return malformed("object at offset %d is larger than %d bytes", off, maxObjectBytes)
		}
		window *= 4
	}
}

// indirectAt parses "num gen obj <object> [stream]" at off. num/gen of -1 accept any.
func (d *doc) indirectAt(off int64, num, gen int) (any, error) {
	var out any
	err := d.parseAt(off, func(p *parser) error {
		n, err := p.token()
		if err != nil {
			return err
		}
		g, err := p.token()
		if err != nil {
			return err
		}
		kw, err := p.token()
		if err != nil {
			return err
		}
		ni, ok1 := n.(int64)
		gi, ok2 := g.(int64)
		if !ok1 || !ok2 || kw != keyword("obj") {
			return malformed("no object header at offset %d", off)
		}
		if (num >= 0 && ni != int64(num)) || (gen >= 0 && gi != int64(gen)) {
			return malformed("object at offset %d is %d %d, want %d %d", off, ni, gi, num, gen)
		}
		obj, err := p.object(0)
		if err != nil {
			return err
		}
		out = obj
		dct, isDict := obj.(dict)
		if !isDict {
			return nil
		}
		save := p.pos
		tok, err := p.token()
		if err != nil {
			if errors.Is(err, errNeedMore) {
				return err
			}
			p.pos = save
			return nil
		}
		if tok != keyword("stream") {
			return nil
		}
		// "stream" is followed by CRLF or LF (a lone CR is tolerated).
		if p.pos < len(p.buf) && p.buf[p.pos] == '\r' {
			p.pos++
		}
		if p.pos >= len(p.buf) {
			if p.eof {
				return malformed("stream at offset %d has no data", off)
			}
			return errNeedMore
		}
		if p.buf[p.pos] == '\n' {
			p.pos++
		}
		out = stream{dict: dct, dataOff: p.base + int64(p.pos)}
		return nil
	})
	return out, err
}

func (d *doc) resolve(v any) (any, error) {
	r, ok := v.(ref)
	if !ok {
		return v, nil
	}
	return d.object(r)
}

func (d *doc) object(r ref) (any, error) {
	d.resolves++
	if d.resolves > maxResolves {
		return nil, malformed("more than %d object resolutions", maxResolves)
	}
	e, ok := d.xref[r.num]
	if !ok || e.kind == 0 {
		return nil, malformed("object %d %d R is missing", r.num, r.gen)
	}
	if d.resolve1 == nil {
		d.resolve1 = map[int]bool{}
	}
	if d.resolve1[r.num] {
		return nil, malformed("object %d refers to itself", r.num)
	}
	d.resolve1[r.num] = true
	defer delete(d.resolve1, r.num)
	if e.kind == 1 {
		return d.indirectAt(e.offset, r.num, r.gen)
	}
	return d.fromObjStm(int(e.offset), e.index, r.num)
}

func (d *doc) fromObjStm(stmNum, index, num int) (any, error) {
	st, err := d.loadObjStm(stmNum)
	if err != nil {
		return nil, err
	}
	if index < 0 || index >= len(st.nums) || st.nums[index] != num {
		return nil, malformed("object %d not at index %d of object stream %d", num, index, stmNum)
	}
	start := st.first + st.offs[index]
	if start < 0 || start > len(st.data) {
		return nil, malformed("bad offset in object stream %d", stmNum)
	}
	p := &parser{buf: st.data[start:], eof: true}
	obj, err := p.object(0)
	if errors.Is(err, errNeedMore) {
		return nil, malformed("truncated object in object stream %d", stmNum)
	}
	return obj, err
}

func (d *doc) loadObjStm(num int) (*objStm, error) {
	if st, ok := d.objstms[num]; ok {
		if st == nil {
			return nil, malformed("object stream %d is nested", num)
		}
		return st, nil
	}
	if len(d.objstms) >= maxObjStms {
		return nil, malformed("more than %d object streams", maxObjStms)
	}
	e, ok := d.xref[num]
	if !ok || e.kind != 1 {
		return nil, malformed("object stream %d must be stored directly in the file", num)
	}
	d.objstms[num] = nil // guards against an object stream that refers to itself
	obj, err := d.indirectAt(e.offset, num, -1)
	if err != nil {
		return nil, err
	}
	s, ok := obj.(stream)
	if !ok || s.dict["Type"] != name("ObjStm") {
		return nil, malformed("object %d is not an object stream", num)
	}
	n, ok1 := s.dict["N"].(int64)
	first, ok2 := s.dict["First"].(int64)
	if !ok1 || !ok2 || n < 0 || n > maxObjStmN || first < 0 {
		return nil, malformed("bad object stream %d header", num)
	}
	data, err := d.streamData(s)
	if err != nil {
		return nil, err
	}
	if first > int64(len(data)) {
		return nil, malformed("object stream %d /First past its data", num)
	}
	p := &parser{buf: data[:first], eof: true}
	res := &objStm{data: data, first: int(first)}
	for i := int64(0); i < n; i++ {
		a, err := p.token()
		if err != nil {
			return nil, malformed("bad object stream %d header", num)
		}
		b, err := p.token()
		if err != nil {
			return nil, malformed("bad object stream %d header", num)
		}
		on, ok1 := a.(int64)
		oo, ok2 := b.(int64)
		if !ok1 || !ok2 || on < 0 || oo < 0 || on > maxXrefEntries || oo > int64(len(data)) {
			return nil, malformed("bad object stream %d header", num)
		}
		res.nums = append(res.nums, int(on))
		res.offs = append(res.offs, int(oo))
	}
	d.objstms[num] = res
	return res, nil
}

// streamData returns the decoded data of an xref or object stream.
func (d *doc) streamData(s stream) ([]byte, error) {
	lv, err := d.resolve(s.dict["Length"])
	if err != nil {
		return nil, err
	}
	length, ok := lv.(int64)
	if !ok || length < 0 {
		return nil, malformed("bad stream /Length")
	}
	if length > maxStreamRaw {
		return nil, malformed("stream longer than %d bytes", maxStreamRaw)
	}
	if s.dataOff+length > d.size {
		return nil, malformed("stream runs past the end of the file (truncated?)")
	}
	raw, err := d.readAt(s.dataOff, int(length))
	if err != nil {
		return nil, err
	}
	filter, err := d.resolve(s.dict["Filter"])
	if err != nil {
		return nil, err
	}
	parms, err := d.resolve(s.dict["DecodeParms"])
	if err != nil {
		return nil, err
	}
	if arr, ok := filter.([]any); ok {
		switch len(arr) {
		case 0:
			filter = nil
		case 1:
			filter = arr[0]
		default:
			return nil, malformed("chained stream filters are not supported")
		}
		if pa, ok := parms.([]any); ok {
			if len(pa) > 1 {
				return nil, malformed("bad /DecodeParms")
			}
			parms = nil
			if len(pa) == 1 {
				parms = pa[0]
			}
		}
	}
	switch filter {
	case nil:
		return raw, nil
	case name("FlateDecode"):
	default:
		return nil, malformed("stream filter %v is not supported", filter)
	}
	out, err := d.inflate(raw)
	if err != nil {
		return nil, err
	}
	if parms == nil {
		return out, nil
	}
	pd, ok := parms.(dict)
	if !ok {
		return nil, malformed("bad /DecodeParms")
	}
	return unpredict(out, pd)
}

func (d *doc) inflate(raw []byte) ([]byte, error) {
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, malformed("bad FlateDecode data: %v", err)
	}
	defer zr.Close()
	limit := int64(maxStreamOut)
	if rem := maxInflated - d.inflated; rem < limit {
		limit = rem
	}
	out, err := io.ReadAll(io.LimitReader(zr, limit+1))
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, malformed("bad FlateDecode data: %v", err)
	}
	if err != nil && len(out) == 0 {
		return nil, malformed("bad FlateDecode data: %v", err)
	}
	if int64(len(out)) > limit {
		return nil, malformed("decompressed stream data exceeds its limit")
	}
	d.inflated += int64(len(out))
	return out, nil
}

// unpredict reverses a PNG predictor (/Predictor >= 10), the only kind TeX engines use.
func unpredict(data []byte, parms dict) ([]byte, error) {
	pred := int64(1)
	if v, ok := parms["Predictor"]; ok {
		p, ok := v.(int64)
		if !ok {
			return nil, malformed("bad /Predictor")
		}
		pred = p
	}
	if pred == 1 {
		return data, nil
	}
	if pred < 10 || pred > 15 {
		return nil, malformed("predictor %d is not supported", pred)
	}
	geti := func(k name, def int64) (int64, error) {
		v, ok := parms[k]
		if !ok {
			return def, nil
		}
		n, ok := v.(int64)
		if !ok {
			return 0, malformed("bad /%s", k)
		}
		return n, nil
	}
	colors, err := geti("Colors", 1)
	if err != nil {
		return nil, err
	}
	bpc, err := geti("BitsPerComponent", 8)
	if err != nil {
		return nil, err
	}
	cols, err := geti("Columns", 1)
	if err != nil {
		return nil, err
	}
	if colors < 1 || colors > 32 || bpc != 8 || cols < 1 || cols > 1<<20 {
		return nil, malformed("predictor parameters are not supported")
	}
	bpp := int(colors)
	rowLen := int(colors * cols)
	if len(data)%(rowLen+1) != 0 {
		return nil, malformed("predicted data is not a whole number of rows")
	}
	rows := len(data) / (rowLen + 1)
	out := make([]byte, 0, rows*rowLen)
	prev := make([]byte, rowLen)
	for i := 0; i < rows; i++ {
		row := data[i*(rowLen+1) : (i+1)*(rowLen+1)]
		ft, cur := row[0], row[1:]
		for j := range cur {
			var left, upLeft byte
			if j >= bpp {
				left, upLeft = cur[j-bpp], prev[j-bpp]
			}
			up := prev[j]
			switch ft {
			case 0:
			case 1:
				cur[j] += left
			case 2:
				cur[j] += up
			case 3:
				cur[j] += byte((int(left) + int(up)) / 2)
			case 4:
				cur[j] += paeth(left, up, upLeft)
			default:
				return nil, malformed("bad PNG filter type %d", ft)
			}
		}
		out = append(out, cur...)
		copy(prev, cur)
	}
	return out, nil
}

func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	switch {
	case pa <= pb && pa <= pc:
		return a
	case pb <= pc:
		return b
	default:
		return c
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// ---------------------------------------------------------------------------------------
// Page tree

func (d *doc) countPages() (int, error) {
	rootRef, ok := d.trailer["Root"].(ref)
	if !ok {
		return 0, malformed("trailer has no /Root reference")
	}
	root, err := d.object(rootRef)
	if err != nil {
		return 0, err
	}
	cat, ok := root.(dict)
	if !ok {
		return 0, malformed("/Root is not a dictionary")
	}
	pagesRef, ok := cat["Pages"].(ref)
	if !ok {
		return 0, malformed("catalog has no /Pages reference")
	}
	w := &walker{d: d, seen: map[int]bool{}}
	n, isPage, err := w.node(pagesRef, 0)
	if err != nil {
		return 0, err
	}
	if isPage {
		return 0, malformed("/Root /Pages is a page, not a page tree")
	}
	return n, nil
}

type walker struct {
	d     *doc
	seen  map[int]bool
	nodes int
	pages int
}

// node returns the number of leaves under r and whether r is itself a leaf page.
func (w *walker) node(r ref, depth int) (int, bool, error) {
	if depth > maxTreeDepth {
		return 0, false, malformed("page tree deeper than %d", maxTreeDepth)
	}
	if w.seen[r.num] {
		return 0, false, malformed("page tree visits object %d twice (cyclic /Kids?)", r.num)
	}
	w.seen[r.num] = true
	w.nodes++
	if w.nodes > maxTreeNodes {
		return 0, false, malformed("page tree has more than %d nodes", maxTreeNodes)
	}
	obj, err := w.d.object(r)
	if err != nil {
		return 0, false, err
	}
	nd, ok := obj.(dict)
	if !ok {
		return 0, false, malformed("page tree node %d is not a dictionary", r.num)
	}
	typ := nd["Type"]
	kids, hasKids := nd["Kids"]
	if typ == name("Page") || (typ == nil && !hasKids) {
		w.pages++
		if w.pages > MaxPages {
			return 0, false, malformed("more than %d pages", MaxPages)
		}
		return 1, true, nil
	}
	if typ != name("Pages") && typ != nil {
		return 0, false, malformed("page tree node %d has /Type %v", r.num, typ)
	}
	kv, err := w.d.resolve(kids)
	if err != nil {
		return 0, false, err
	}
	arr, ok := kv.([]any)
	if !ok {
		return 0, false, malformed("page tree node %d has no /Kids array", r.num)
	}
	declared, err := w.d.resolve(nd["Count"])
	if err != nil {
		return 0, false, err
	}
	want, ok := declared.(int64)
	if !ok || want < 0 || want > MaxPages {
		return 0, false, malformed("page tree node %d has a bad /Count", r.num)
	}
	total := 0
	for _, k := range arr {
		kr, ok := k.(ref)
		if !ok {
			return 0, false, malformed("page tree node %d has a direct kid", r.num)
		}
		n, _, err := w.node(kr, depth+1)
		if err != nil {
			return 0, false, err
		}
		total += n
	}
	if int64(total) != want {
		return 0, false, malformed("page tree node %d declares /Count %d but has %d pages", r.num, want, total)
	}
	return total, false, nil
}

// ---------------------------------------------------------------------------------------
// Lexer and object parser

// errNeedMore means the parser reached the end of its buffer before the file ended.
var errNeedMore = errors.New("pdfpages: need more input")

type parser struct {
	buf  []byte
	pos  int
	eof  bool  // buf ends where the input ends
	base int64 // absolute offset of buf[0]
}

func isSpace(c byte) bool {
	return c == 0 || c == '\t' || c == '\n' || c == '\f' || c == '\r' || c == ' '
}

func isDelim(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func (p *parser) end() error {
	if p.eof {
		return malformed("unexpected end of data")
	}
	return errNeedMore
}

func (p *parser) skipSpace() {
	for p.pos < len(p.buf) {
		c := p.buf[p.pos]
		if isSpace(c) {
			p.pos++
			continue
		}
		if c == '%' {
			for p.pos < len(p.buf) && p.buf[p.pos] != '\n' && p.buf[p.pos] != '\r' {
				p.pos++
			}
			continue
		}
		return
	}
}

// Token kinds that are not values.
type delim string

// token returns the next token: int64, float64, name, pdfString, keyword (including true,
// false and null), or a delim ("[", "]", "<<", ">>", "{", "}").
func (p *parser) token() (any, error) {
	p.skipSpace()
	if p.pos >= len(p.buf) {
		return nil, p.end()
	}
	c := p.buf[p.pos]
	switch c {
	case '[', ']', '{', '}':
		p.pos++
		return delim(c), nil
	case '<':
		if p.pos+1 >= len(p.buf) {
			return nil, p.end()
		}
		if p.buf[p.pos+1] == '<' {
			p.pos += 2
			return delim("<<"), nil
		}
		return p.hexString()
	case '>':
		if p.pos+1 >= len(p.buf) {
			return nil, p.end()
		}
		if p.buf[p.pos+1] == '>' {
			p.pos += 2
			return delim(">>"), nil
		}
		return nil, malformed("stray '>'")
	case '(':
		return p.litString()
	case ')':
		return nil, malformed("stray ')'")
	case '/':
		p.pos++
		start := p.pos
		for p.pos < len(p.buf) && !isSpace(p.buf[p.pos]) && !isDelim(p.buf[p.pos]) {
			p.pos++
		}
		if p.pos >= len(p.buf) && !p.eof {
			return nil, errNeedMore
		}
		return name(decodeName(p.buf[start:p.pos])), nil
	}
	start := p.pos
	for p.pos < len(p.buf) && !isSpace(p.buf[p.pos]) && !isDelim(p.buf[p.pos]) {
		p.pos++
	}
	if p.pos >= len(p.buf) && !p.eof {
		return nil, errNeedMore
	}
	word := p.buf[start:p.pos]
	if num, ok := parseNumber(word); ok {
		return num, nil
	}
	return keyword(word), nil
}

func decodeName(b []byte) string {
	if bytes.IndexByte(b, '#') < 0 {
		return string(b)
	}
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == '#' && i+2 < len(b) {
			if v, err := strconv.ParseUint(string(b[i+1:i+3]), 16, 8); err == nil {
				out = append(out, byte(v))
				i += 2
				continue
			}
		}
		out = append(out, b[i])
	}
	return string(out)
}

func parseNumber(w []byte) (any, bool) {
	if len(w) == 0 {
		return nil, false
	}
	digits, dot := 0, false
	for i, c := range w {
		switch {
		case c >= '0' && c <= '9':
			digits++
		case (c == '+' || c == '-') && i == 0:
		case c == '.' && !dot:
			dot = true
		default:
			return nil, false
		}
	}
	if digits == 0 {
		return nil, false
	}
	if !dot {
		if v, err := strconv.ParseInt(string(w), 10, 64); err == nil {
			return v, true
		}
	}
	v, err := strconv.ParseFloat(string(w), 64)
	if err != nil {
		return float64(0), true // out-of-range reals are never used for counting
	}
	return v, true
}

func (p *parser) hexString() (any, error) {
	p.pos++ // '<'
	end := bytes.IndexByte(p.buf[p.pos:], '>')
	if end < 0 {
		return nil, p.end()
	}
	s := pdfString(p.buf[p.pos : p.pos+end])
	p.pos += end + 1
	return s, nil
}

func (p *parser) litString() (any, error) {
	p.pos++ // '('
	start, depth := p.pos, 1
	for p.pos < len(p.buf) {
		switch p.buf[p.pos] {
		case '\\':
			p.pos += 2
			continue
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				s := pdfString(p.buf[start:p.pos])
				p.pos++
				return s, nil
			}
		}
		p.pos++
	}
	return nil, p.end()
}

// object parses one value, resolving "num gen R" into a ref.
func (p *parser) object(depth int) (any, error) {
	if depth > maxNesting {
		return nil, malformed("objects nested deeper than %d", maxNesting)
	}
	tok, err := p.token()
	if err != nil {
		return nil, err
	}
	return p.value(tok, depth)
}

func (p *parser) value(tok any, depth int) (any, error) {
	switch t := tok.(type) {
	case int64:
		save := p.pos
		if t >= 0 && t <= maxXrefEntries {
			g, err := p.token()
			if errors.Is(err, errNeedMore) {
				return nil, err
			}
			if gi, ok := g.(int64); ok && err == nil && gi >= 0 && gi <= 65535 {
				r, err := p.token()
				if errors.Is(err, errNeedMore) {
					return nil, err
				}
				if err == nil && r == keyword("R") {
					return ref{num: int(t), gen: int(gi)}, nil
				}
			}
		}
		p.pos = save
		return t, nil
	case keyword:
		switch t {
		case "true":
			return true, nil
		case "false":
			return false, nil
		case "null":
			return nil, nil
		}
		return t, nil
	case delim:
		switch t {
		case "[":
			var arr []any
			for {
				tok, err := p.token()
				if err != nil {
					return nil, err
				}
				if tok == delim("]") {
					if arr == nil {
						arr = []any{}
					}
					return arr, nil
				}
				v, err := p.valueNested(tok, depth)
				if err != nil {
					return nil, err
				}
				arr = append(arr, v)
			}
		case "<<":
			dct := dict{}
			for {
				tok, err := p.token()
				if err != nil {
					return nil, err
				}
				if tok == delim(">>") {
					return dct, nil
				}
				key, ok := tok.(name)
				if !ok {
					return nil, malformed("dictionary key is not a name")
				}
				vt, err := p.token()
				if err != nil {
					return nil, err
				}
				if vt == delim(">>") {
					return nil, malformed("dictionary key /%s has no value", key)
				}
				v, err := p.valueNested(vt, depth)
				if err != nil {
					return nil, err
				}
				dct[key] = v
			}
		}
		return nil, malformed("unexpected %q", string(t))
	}
	return tok, nil
}

func (p *parser) valueNested(tok any, depth int) (any, error) {
	if dl, ok := tok.(delim); ok && (dl == "[" || dl == "<<") && depth+1 > maxNesting {
		return nil, malformed("objects nested deeper than %d", maxNesting)
	}
	return p.value(tok, depth+1)
}
