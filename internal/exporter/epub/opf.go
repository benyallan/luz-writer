package epub

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// Metadata is the publication metadata written to content.opf. Title, Language, Identifier
// and Modified are required by EPUB 3.2; Creators may be empty.
type Metadata struct {
	Title      string
	Creators   []string
	Language   string // BCP 47 tag, e.g. "pt-BR"
	Identifier string // unique publication id; see DefaultIdentifier
	Modified   time.Time
}

// DefaultIdentifier is the identifier used when the project has no other: "urn:uuid:" followed by
// the project id's 128 bits written as a UUID (ids.UUID), so it is stable per project and has
// the UUID syntax a urn:uuid requires. A project id that is not a ULID wraps
// ErrInvalidMetadata.
func DefaultIdentifier(projectID string) (string, error) {
	u, err := ids.UUID(projectID)
	if err != nil {
		return "", fmt.Errorf("%w: project id %q is not a ULID", ErrInvalidMetadata, projectID)
	}
	return "urn:uuid:" + u, nil
}

// The package document, marshalled with encoding/xml so every value is escaped.
type opfPackage struct {
	XMLName          xml.Name     `xml:"package"`
	Xmlns            string       `xml:"xmlns,attr"`
	Version          string       `xml:"version,attr"`
	UniqueIdentifier string       `xml:"unique-identifier,attr"`
	Lang             string       `xml:"xml:lang,attr"`
	Metadata         opfMetadata  `xml:"metadata"`
	Manifest         []opfItem    `xml:"manifest>item"`
	Spine            []opfItemref `xml:"spine>itemref"`
}

type opfMetadata struct {
	XmlnsDC    string       `xml:"xmlns:dc,attr"`
	Identifier opfDCValue   `xml:"dc:identifier"`
	Title      opfDCValue   `xml:"dc:title"`
	Language   string       `xml:"dc:language"`
	Creators   []opfDCValue `xml:"dc:creator"`
	Meta       []opfMeta    `xml:"meta"`
}

type opfDCValue struct {
	ID    string `xml:"id,attr,omitempty"`
	Value string `xml:",chardata"`
}

type opfMeta struct {
	Property string `xml:"property,attr"`
	Value    string `xml:",chardata"`
}

type opfItem struct {
	ID         string `xml:"id,attr"`
	Href       string `xml:"href,attr"`
	MediaType  string `xml:"media-type,attr"`
	Properties string `xml:"properties,attr,omitempty"`
}

type opfItemref struct {
	IDRef string `xml:"idref,attr"`
}

// buildPackage validates meta and spine against the manifest and renders content.opf.
func buildPackage(meta Metadata, items []ManifestItem, spine []string) ([]byte, error) {
	title := strings.TrimSpace(meta.Title)
	lang := strings.TrimSpace(meta.Language)
	ident := strings.TrimSpace(meta.Identifier)
	switch {
	case title == "":
		return nil, fmt.Errorf("%w: empty title", ErrInvalidMetadata)
	case lang == "":
		return nil, fmt.Errorf("%w: empty language", ErrInvalidMetadata)
	case ident == "":
		return nil, fmt.Errorf("%w: empty identifier", ErrInvalidMetadata)
	case meta.Modified.IsZero():
		return nil, fmt.Errorf("%w: zero modified time", ErrInvalidMetadata)
	}

	byHref := make(map[string]ManifestItem, len(items))
	hasNav := false
	for _, it := range items {
		byHref[it.Href] = it
		if slices.Contains(strings.Fields(it.Properties), "nav") {
			hasNav = true
		}
	}
	if !hasNav {
		return nil, fmt.Errorf("%w: no manifest item has the \"nav\" property", ErrInvalidSpine)
	}
	if len(spine) == 0 {
		return nil, fmt.Errorf("%w: empty", ErrInvalidSpine)
	}
	refs := make([]opfItemref, 0, len(spine))
	seen := make(map[string]bool, len(spine))
	for _, href := range spine {
		it, ok := byHref[href]
		switch {
		case !ok:
			return nil, fmt.Errorf("%w: %q was not added", ErrInvalidSpine, href)
		case seen[href]:
			return nil, fmt.Errorf("%w: %q listed twice", ErrInvalidSpine, href)
		case it.MediaType != xhtmlMediaType:
			return nil, fmt.Errorf("%w: %q is %s, not %s", ErrInvalidSpine, href, it.MediaType, xhtmlMediaType)
		}
		seen[href] = true
		refs = append(refs, opfItemref{IDRef: it.ID})
	}

	pkg := opfPackage{
		Xmlns:            "http://www.idpf.org/2007/opf",
		Version:          "3.0", // EPUB 3.2 keeps the package version attribute at 3.0
		UniqueIdentifier: "pub-id",
		Lang:             lang,
		Metadata: opfMetadata{
			XmlnsDC:    "http://purl.org/dc/elements/1.1/",
			Identifier: opfDCValue{ID: "pub-id", Value: ident},
			Title:      opfDCValue{Value: title},
			Language:   lang,
			Meta: []opfMeta{{
				Property: "dcterms:modified",
				Value:    meta.Modified.UTC().Format("2006-01-02T15:04:05Z"),
			}},
		},
		Spine: refs,
	}
	for _, c := range meta.Creators {
		if c = strings.TrimSpace(c); c != "" {
			id := fmt.Sprintf("creator-%d", len(pkg.Metadata.Creators)+1)
			pkg.Metadata.Creators = append(pkg.Metadata.Creators, opfDCValue{ID: id, Value: c})
		}
	}
	for _, it := range items {
		item := opfItem(it)
		// Manifest hrefs are URLs: percent-encode the path (a space becomes %20).
		item.Href = (&url.URL{Path: it.Href}).EscapedPath()
		pkg.Manifest = append(pkg.Manifest, item)
	}

	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(pkg); err != nil {
		return nil, fmt.Errorf("epub: encode content.opf: %w", err)
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}
