package exporter

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"unicode/utf16"
)

func utf16Bytes(order binary.AppendByteOrder, s string) string {
	b := make([]byte, 0, 2*len(s))
	for _, u := range utf16.Encode([]rune("\uFEFF" + s)) {
		b = order.AppendUint16(b, u)
	}
	return string(b)
}

// LW-240: the content must be of the type the extension names.
func TestEPUBImageType(t *testing.T) {
	t.Parallel()
	const svg = `<svg xmlns="http://www.w3.org/2000/svg"/>`
	png := string(tinyPNG(t))
	jpeg := "\xff\xd8\xff\xe0 jpeg"
	webp := "RIFF\x10\x00\x00\x00WEBPVP8 data"
	cases := []struct {
		name, asset, data, want string
		msg                     string // part of the error, when want is ""
	}{
		{"png", "assets/a.png", png, "image/png", ""},
		{"upper-case extension", "assets/a.PNG", png, "image/png", ""},
		{"jpg", "assets/a.jpg", jpeg, "image/jpeg", ""},
		{"jpeg", "assets/a.jpeg", jpeg, "image/jpeg", ""},
		{"gif", "assets/a.gif", "GIF89a....", "image/gif", ""},
		{"webp", "assets/a.webp", webp, "image/webp", ""},
		{"svg", "assets/a.svg", svg, "image/svg+xml", ""},
		{"svg with prolog", "assets/a.svg", "\uFEFF<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?>\n<!-- c -->\n<!DOCTYPE svg [<!ENTITY ns_svg \"http://www.w3.org/2000/svg\">]>\n<svg xmlns=\"&ns_svg;\"><g/></svg>", "image/svg+xml", ""},
		{"svg with a prefix", "assets/a.svg", `<s:svg xmlns:s="http://www.w3.org/2000/svg"/>`, "image/svg+xml", ""},
		{"svg in UTF-16 LE", "assets/a.svg", utf16Bytes(binary.LittleEndian, "<?xml version=\"1.0\" encoding=\"UTF-16\"?><!-- é -->"+svg), "image/svg+xml", ""},
		{"svg in UTF-16 BE", "assets/a.svg", utf16Bytes(binary.BigEndian, svg), "image/svg+xml", ""},

		{"png named jpg", "assets/a.jpg", png, "", `"assets/a.jpg" has PNG content: rename it to match its content, or convert it to JPEG`},
		{"webp named png", "assets/a.png", webp, "", "has WebP content"},
		{"svg named png", "assets/a.png", svg, "", "has SVG content"},
		{"png named svg", "assets/a.svg", png, "", "has PNG content"},
		{"html named svg", "assets/a.svg", "<html><svg/></html>", "", "is not a readable SVG image"},
		{"text before the root", "assets/a.svg", "hello " + svg, "", "is not a readable SVG image"},
		{"gzipped svg", "assets/a.svg", "\x1f\x8b\x08\x00", "", "is not a readable SVG image"},
		{"empty file", "assets/a.png", "", "", "is not a readable PNG image"},
		{"unknown extension", "assets/a.pdf", "%PDF-1.4", "", "use PNG, JPEG, GIF, SVG or WebP"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := epubImageType(c.asset, []byte(c.data))
			if got != c.want {
				t.Errorf("type = %q, want %q (err %v)", got, c.want, err)
			}
			if c.want != "" {
				if err != nil {
					t.Errorf("err = %v", err)
				}
				return
			}
			if !errors.Is(err, ErrUnsupportedImage) || !strings.Contains(err.Error(), c.msg) {
				t.Errorf("err = %v, want ErrUnsupportedImage with %q", err, c.msg)
			}
		})
	}
}
