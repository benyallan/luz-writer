package epub

import (
	_ "embed"
	"strings"
)

// StyleCSS is the clean base stylesheet every EPUB carries (04-export §PIPELINE epub).
//
//go:embed style.css
var StyleCSS []byte

// NavEntry is one entry of the table of contents. Href is relative to the nav document
// (e.g. "sections/sec-01.xhtml#intro"); an entry with an empty Href is a heading for its
// children. Children nest under it.
type NavEntry struct {
	Title    string
	Href     string
	Children []NavEntry
}

// BuildNav renders the EPUB navigation document (nav.xhtml) with a nested
// <nav epub:type="toc"><ol> holding entries. Titles and hrefs are XML-escaped; an empty title
// becomes "Untitled". An entry with no Href renders as a <span> heading and, since EPUB
// requires a span heading to have children, is dropped when it has none.
//
// EPUB requires at least one entry: callers pass one per section, so entries is never empty
// in a built book; given none, BuildNav still writes an empty, well-formed list.
func BuildNav(entries []NavEntry) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n<!DOCTYPE html>\n")
	b.WriteString(`<html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops">` + "\n")
	b.WriteString("<head>\n<meta charset=\"utf-8\"/>\n<title>Contents</title>\n</head>\n<body>\n")
	b.WriteString(`<nav epub:type="toc" id="toc">` + "\n<h1>Contents</h1>\n")
	writeNavList(&b, entries, 0)
	b.WriteString("</nav>\n</body>\n</html>\n")
	return []byte(b.String())
}

func writeNavList(b *strings.Builder, entries []NavEntry, depth int) {
	indent := strings.Repeat("  ", depth)
	b.WriteString(indent + "<ol>\n")
	for _, e := range entries {
		if e.Href == "" && !hasLinkedEntry(e.Children) {
			continue
		}
		title := strings.TrimSpace(e.Title)
		if title == "" {
			title = "Untitled"
		}
		b.WriteString(indent + "  <li>")
		if e.Href != "" {
			b.WriteString(`<a href="` + esc(e.Href) + `">` + esc(title) + "</a>")
		} else {
			b.WriteString("<span>" + esc(title) + "</span>")
		}
		if hasLinkedEntry(e.Children) {
			b.WriteString("\n")
			writeNavList(b, e.Children, depth+2)
			b.WriteString(indent + "  ")
		}
		b.WriteString("</li>\n")
	}
	b.WriteString(indent + "</ol>\n")
}

// hasLinkedEntry reports whether entries hold at least one entry that will be rendered.
func hasLinkedEntry(entries []NavEntry) bool {
	for _, e := range entries {
		if e.Href != "" || hasLinkedEntry(e.Children) {
			return true
		}
	}
	return false
}
