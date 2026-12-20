package exporter

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
)

// ErrUnsupportedImage: a bookImage EPUB reading systems cannot show: its type is not one of
// epubImageTypes, or its content is not of the type its extension names.
var ErrUnsupportedImage = errors.New("exporter: image type not supported in EPUB")

// epubImageTypes are the image types an EPUB may carry without a fallback, by lower-case
// extension: the core media types of EPUB 3.2, plus WebP, a core media type since EPUB 3.3
// that epubcheck 5 accepts (D-48).
var epubImageTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".svg":  "image/svg+xml",
	".webp": "image/webp",
}

// epubImageType returns the media type of the image asset with content data. The extension
// names the type and the content must match it, because epubcheck and some reading systems
// refuse a mislabelled file. Errors wrap ErrUnsupportedImage and say what to change.
func epubImageType(asset string, data []byte) (string, error) {
	want, ok := epubImageTypes[strings.ToLower(path.Ext(asset))]
	if !ok {
		return "", fmt.Errorf("%w: %q (use PNG, JPEG, GIF, SVG or WebP)", ErrUnsupportedImage, asset)
	}
	got := sniffImage(data)
	if got == want {
		return want, nil
	}
	if got == "" {
		return "", fmt.Errorf("%w: %q is not a readable %s image", ErrUnsupportedImage, asset, imageTypeName(want))
	}
	return "", fmt.Errorf("%w: %q has %s content: rename it to match its content, or convert it to %s",
		ErrUnsupportedImage, asset, imageTypeName(got), imageTypeName(want))
}

// sniffImage returns the media type of the image in data, or "" when it is none of the types
// of epubImageTypes.
func sniffImage(data []byte) string {
	switch mt := http.DetectContentType(data); mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mt
	}
	if isSVG(data) {
		return "image/svg+xml"
	}
	return ""
}

// isSVG reports whether the root element of the XML document data is svg. Only the prolog is
// read. A UTF-16 file (with a byte order mark) is decoded far enough for that.
func isSVG(data []byte) bool {
	switch {
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		data = asciiOfUTF16(data[2:], 0)
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		data = asciiOfUTF16(data[2:], 1)
	}
	d := xml.NewDecoder(bytes.NewReader(data))
	// Only ASCII markup matters here, so any declared encoding is read as bytes, and an entity
	// of an internal DTD (Illustrator writes xmlns="&ns_svg;") is not an error.
	d.CharsetReader = func(_ string, r io.Reader) (io.Reader, error) { return r, nil }
	d.Strict = false
	for {
		tok, err := d.RawToken()
		if err != nil {
			return false
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			return tok.Name.Local == "svg"
		case xml.CharData:
			if len(bytes.TrimSpace(bytes.TrimPrefix(tok, []byte("\uFEFF")))) != 0 {
				return false
			}
		}
	}
}

// asciiOfUTF16 returns the code units of UTF-16 text as ASCII, with "?" for any other one. low
// is the index of the low byte in each pair.
func asciiOfUTF16(data []byte, low int) []byte {
	out := make([]byte, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		c := data[i+low]
		if data[i+1-low] != 0 || c >= 0x80 {
			c = '?'
		}
		out = append(out, c)
	}
	return out
}

// imageTypeName is the name of a media type of epubImageTypes in messages.
func imageTypeName(mediaType string) string {
	switch mediaType {
	case "image/svg+xml":
		return "SVG"
	case "image/webp":
		return "WebP"
	}
	return strings.ToUpper(strings.TrimPrefix(mediaType, "image/"))
}
