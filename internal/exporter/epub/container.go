package epub

import (
	"archive/zip"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"path"
	"strings"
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
	// ErrInvalidHref: an href that is empty, absolute, escapes EPUB/, is not clean, or names
	// the package document.
	ErrInvalidHref = errors.New("epub: invalid href")
	// ErrDuplicateHref: AddFile was called twice with the same href.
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
	hrefs  map[string]bool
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
	return &Writer{zw: zw, hrefs: map[string]bool{}}, nil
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
	if w.hrefs[href] {
		return fmt.Errorf("%w: %q", ErrDuplicateHref, href)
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
	w.hrefs[href] = true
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

// checkHref accepts a clean, relative, forward-slash path inside EPUB/ that is not the package
// document itself.
func checkHref(href string) error {
	switch {
	case href == "",
		strings.HasPrefix(href, "/"),
		strings.Contains(href, `\`),
		strings.ContainsAny(href, "\x00#?"),
		path.Clean(href) != href,
		href == ".." || strings.HasPrefix(href, "../"),
		href == packageHref:
		return fmt.Errorf("%w: %q", ErrInvalidHref, href)
	}
	return nil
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
