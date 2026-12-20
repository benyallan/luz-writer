package epub

import (
	"archive/zip"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"path"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Fixed locations inside the container (04-export §PIPELINE epub).
const (
	mimetypeName    = "mimetype"
	mimetypeContent = "application/epub+zip"
	containerPath   = "META-INF/container.xml"
	packageDir      = "EPUB"
	packagePath     = packageDir + "/content.opf"
	packageHref     = "content.opf"
	opfMediaType    = "application/oebps-package+xml"
	xhtmlMediaType  = "application/xhtml+xml"
)

// Errors returned by Writer. Each is wrapped with the offending value.
var (
	// ErrInvalidHref: an href that is empty, absolute, escapes EPUB/, is not clean, breaks the
	// OCF file-name rules (see checkHref), names the package document, or would be both a file
	// and a folder of another href.
	ErrInvalidHref = errors.New("epub: invalid href")
	// ErrDuplicateHref: AddFile was called twice with the same href, compared after Unicode
	// canonical normalisation and case folding as OCF requires (see foldName).
	ErrDuplicateHref = errors.New("epub: duplicate href")
	// ErrInvalidMediaType: AddFile was given an empty media type.
	ErrInvalidMediaType = errors.New("epub: invalid media type")
	// ErrInvalidMetadata: Close was given metadata that EPUB 3.2 requires but is missing.
	ErrInvalidMetadata = errors.New("epub: invalid metadata")
	// ErrInvalidSpine: the spine is empty, names an href that was not added, names one twice,
	// or names a file that is not XHTML; or no manifest item carries the "nav" property.
	ErrInvalidSpine = errors.New("epub: invalid spine")
	// ErrClosed: the Writer was used after Close.
	ErrClosed = errors.New("epub: writer closed")
)

// ManifestItem is one entry of content.opf's manifest. Href is relative to EPUB/.
type ManifestItem struct {
	ID, Href, MediaType, Properties string
}

// Writer streams an EPUB 3.2 container to an io.Writer. Files are added with AddFile; Close
// writes the package document (EPUB/content.opf) and META-INF/container.xml, then finishes the
// zip. The output is deterministic: entries carry no timestamps and appear in call order.
//
// A Writer is not safe for concurrent use.
type Writer struct {
	zw     *zip.Writer
	items  []ManifestItem
	files  map[string]bool // case-folded hrefs of the files added
	dirs   map[string]bool // case-folded folders those hrefs create
	closed bool
}

// NewWriter starts a container on w. Its first entry is "mimetype", STORED (uncompressed),
// with no extra field and no data descriptor, holding exactly "application/epub+zip" as the
// OCF specification requires.
func NewWriter(w io.Writer) (*Writer, error) {
	zw := zip.NewWriter(w)
	data := []byte(mimetypeContent)
	// CreateRaw with the sizes and CRC known up front writes no data descriptor, and a
	// FileHeader without Modified gets no extended-timestamp extra field.
	fw, err := zw.CreateRaw(&zip.FileHeader{
		Name:               mimetypeName,
		Method:             zip.Store,
		CRC32:              crc32.ChecksumIEEE(data),
		CompressedSize64:   uint64(len(data)),
		UncompressedSize64: uint64(len(data)),
	})
	if err != nil {
		return nil, fmt.Errorf("epub: write mimetype: %w", err)
	}
	if _, err := fw.Write(data); err != nil {
		return nil, fmt.Errorf("epub: write mimetype: %w", err)
	}
	return &Writer{zw: zw, files: map[string]bool{}, dirs: map[string]bool{}}, nil
}

// AddFile stores data at EPUB/<href> (deflated) and lists it in the manifest with the given
// media type and space-separated properties (for example "nav" or "svg"; "" for none).
// Manifest ids are assigned in call order: item-1, item-2, …
func (w *Writer) AddFile(href string, mediaType string, data []byte, props string) error {
	if w.closed {
		return ErrClosed
	}
	if err := checkHref(href); err != nil {
		return err
	}
	key := foldName(href)
	if w.files[key] {
		return fmt.Errorf("%w: %q", ErrDuplicateHref, href)
	}
	if w.dirs[key] {
		return fmt.Errorf("%w: %q is already a folder", ErrInvalidHref, href)
	}
	var parents []string
	for i := strings.IndexByte(key, '/'); i >= 0; i = nextSlash(key, i) {
		if w.files[key[:i]] {
			return fmt.Errorf("%w: %q is inside %q, which is a file", ErrInvalidHref, href, key[:i])
		}
		parents = append(parents, key[:i])
	}
	mediaType = strings.TrimSpace(mediaType)
	if mediaType == "" {
		return fmt.Errorf("%w: empty for %q", ErrInvalidMediaType, href)
	}
	fw, err := w.zw.CreateHeader(&zip.FileHeader{Name: packageDir + "/" + href, Method: zip.Deflate})
	if err != nil {
		return fmt.Errorf("epub: add %q: %w", href, err)
	}
	if _, err := fw.Write(data); err != nil {
		return fmt.Errorf("epub: add %q: %w", href, err)
	}
	w.files[key] = true
	for _, d := range parents {
		w.dirs[d] = true
	}
	w.items = append(w.items, ManifestItem{
		ID:         fmt.Sprintf("item-%d", len(w.items)+1),
		Href:       href,
		MediaType:  mediaType,
		Properties: strings.Join(strings.Fields(props), " "),
	})
	return nil
}

// Close writes EPUB/content.opf (metadata, manifest, and a spine of the given hrefs in reading
// order) and META-INF/container.xml, then finishes the zip. It does not close the underlying
// io.Writer. On a validation error nothing more is written and the Writer stays open, so the
// caller can discard the output; any later call after a successful Close returns ErrClosed.
func (w *Writer) Close(meta Metadata, spine []string) error {
	if w.closed {
		return ErrClosed
	}
	opf, err := buildPackage(meta, w.items, spine)
	if err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		data []byte
	}{{packagePath, opf}, {containerPath, containerXML()}} {
		fw, err := w.zw.CreateHeader(&zip.FileHeader{Name: f.name, Method: zip.Deflate})
		if err != nil {
			return fmt.Errorf("epub: write %s: %w", f.name, err)
		}
		if _, err := fw.Write(f.data); err != nil {
			return fmt.Errorf("epub: write %s: %w", f.name, err)
		}
	}
	w.closed = true
	if err := w.zw.Close(); err != nil {
		return fmt.Errorf("epub: finish zip: %w", err)
	}
	return nil
}

// nextSlash returns the index of the next '/' in s after i, or -1.
func nextSlash(s string, i int) int {
	j := strings.IndexByte(s[i+1:], '/')
	if j < 0 {
		return -1
	}
	return i + 1 + j
}

// OCF limits: a whole path name, and each of its segments.
const (
	maxHrefBytes    = 65535
	maxSegmentBytes = 255
)

// checkHref accepts a clean, relative, forward-slash path inside EPUB/ that is not the package
// document itself (in any case) and follows the OCF 3.2 file-name rules: valid UTF-8, at most
// 65535 bytes, segments of at most 255 bytes, none empty or ending in ".", and none of " * : < > ? \ | #, controls (C0,
// DEL, C1), private-use characters, non-characters, specials (U+FFF0-FFFF) or the tags and
// variation selectors supplement (U+E0000-E0FFF). A ":" would also make the
// first segment read as a URL scheme in content.opf.
//
// Uniqueness after Unicode normalisation and case folding is checked by AddFile (foldName).
func checkHref(href string) error {
	bad := func(why string) error { return fmt.Errorf("%w: %q %s", ErrInvalidHref, href, why) }
	switch {
	case href == "":
		return bad("is empty")
	case len(href) > maxHrefBytes:
		return bad("is longer than 65535 bytes")
	case !utf8.ValidString(href):
		return bad("is not valid UTF-8")
	case strings.HasPrefix(href, "/"):
		return bad("is absolute")
	case path.Clean(href) != href, href == "..", strings.HasPrefix(href, "../"):
		return bad("is not a clean path inside EPUB/")
	case strings.EqualFold(href, packageHref):
		return bad("names the package document")
	}
	for _, seg := range strings.Split(href, "/") {
		if len(seg) > maxSegmentBytes {
			return bad("has a segment longer than 255 bytes")
		}
		if seg == "" || strings.HasSuffix(seg, ".") {
			return bad("has a segment that is empty or ends in \".\"")
		}
	}
	for _, r := range href {
		if forbiddenOCFRune(r) {
			return bad(fmt.Sprintf("contains the forbidden character %U", r))
		}
	}
	return nil
}

// forbiddenOCFRune reports the characters OCF 3.2 forbids in file names, plus '#', which would
// start a fragment in an href.
func forbiddenOCFRune(r rune) bool {
	switch {
	case strings.ContainsRune(`"*:<>?\|#`, r),
		r <= 0x1F, r == 0x7F, r >= 0x80 && r <= 0x9F, // C0, DEL, C1
		r >= 0xE000 && r <= 0xF8FF, r >= 0xF0000, // private use (BMP and planes 15-16)
		r >= 0xFDD0 && r <= 0xFDEF, r&0xFFFE == 0xFFFE, // non-characters
		r >= 0xFFF0 && r <= 0xFFFF,   // specials, including U+FFFD
		r >= 0xE0000 && r <= 0xE0FFF: // tags and variation selectors supplement
		return true
	}
	return false
}

// containerXML points reading systems at the package document.
func containerXML() []byte {
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles>
    <rootfile full-path="` + packagePath + `" media-type="` + opfMediaType + `"/>
  </rootfiles>
</container>
`)
}

// foldName is the key under which OCF compares file names: the Unicode canonical caseless
// match NFC(Fold(NFD(name))) (ADR-0001 #8). "é" precomposed and "e"+U+0301 get one key, and so
// do "ß" and "SS".
func foldName(name string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFD.String(name)))
}
