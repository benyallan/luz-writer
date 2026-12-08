package ast

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

// Errors of TextAfterAnchor and ReplaceAfterAnchor. Both wrap ErrValidationFailed, so the
// bridge maps them to ERR_VALIDATION_FAILED (D-31).
var (
	// ErrAnchorNotFound means no annotationAnchor with the given id is in doc.
	ErrAnchorNotFound = fmt.Errorf("ast: annotationAnchor not found: %w", ErrValidationFailed)
	// ErrStaleAnchorText means the text after the anchor no longer equals the expected text.
	ErrStaleAnchorText = fmt.Errorf("ast: text after annotationAnchor has changed: %w", ErrValidationFailed)
)

// errEmptyOriginal is returned by ReplaceAfterAnchor when original is empty: a proposal must
// replace at least one rune.
var errEmptyOriginal = fmt.Errorf("ast: original text must not be empty: %w", ErrValidationFailed)

// anchorSite locates an annotationAnchor: the index path from doc.Doc to its parent and the
// anchor's index in the parent's Content.
type anchorSite struct {
	parent []int
	index  int
}

// findAnchor returns the site of the annotationAnchor whose attrs.id is anchorID.
func findAnchor(doc *NodeDocument, anchorID string) (anchorSite, error) {
	var site anchorSite
	found := false
	Walk(doc.Doc, func(path []int, n Node) bool {
		if found {
			return false
		}
		if n.Type == NodeAnnotationAnchor && len(path) > 0 {
			if id, ok := n.Attrs["id"].(string); ok && id == anchorID {
				site = anchorSite{parent: path[:len(path)-1], index: path[len(path)-1]}
				found = true
				return false
			}
		}
		return true
	})
	if !found {
		return anchorSite{}, fmt.Errorf("%w: %q", ErrAnchorNotFound, anchorID)
	}
	return site, nil
}

// nodeAt returns a pointer to the node at path below root.
func nodeAt(root *Node, path []int) *Node {
	n := root
	for _, i := range path {
		n = &n.Content[i]
	}
	return n
}

// TextAfterAnchor returns up to n runes of text that follow the annotationAnchor anchorID
// (D-31). The text is read from the text nodes right after the anchor in the same inline
// parent, crossing mark boundaries. Any other inline node (hardBreak, footnote,
// annotationAnchor) and the end of the block stop it, so the result is shorter than n runes
// when the run ends first. It returns ErrAnchorNotFound when doc has no such anchor.
// TextAfterAnchor never mutates doc.
func TextAfterAnchor(doc *NodeDocument, anchorID string, n int) (string, error) {
	if doc == nil {
		return "", errors.New("ast: nil document")
	}
	if n < 0 {
		return "", fmt.Errorf("ast: negative rune count %d", n)
	}
	site, err := findAnchor(doc, anchorID)
	if err != nil {
		return "", err
	}
	siblings := nodeAt(&doc.Doc, site.parent).Content
	var b strings.Builder
	left := n
	for _, c := range siblings[site.index+1:] {
		if left == 0 || c.Type != NodeText {
			break
		}
		for _, r := range c.Text {
			if left == 0 {
				break
			}
			b.WriteRune(r)
			left--
		}
	}
	return b.String(), nil
}

// ReplaceAfterAnchor replaces the text that follows the annotationAnchor anchorID with
// proposed, provided that text (as read by TextAfterAnchor) equals original (D-31).
//
// The replaced span crosses mark boundaries but never leaves the anchor's inline parent. The
// new text takes the marks of the first replaced rune; text nodes left empty are removed and
// adjacent text nodes of that parent with identical marks are merged. The anchor stays in
// place. An empty proposed deletes the span.
//
// It returns ErrAnchorNotFound when doc has no such anchor and ErrStaleAnchorText when the
// text no longer matches; original must not be empty. doc is changed only when it returns nil.
func ReplaceAfterAnchor(doc *NodeDocument, anchorID, original, proposed string) error {
	if doc == nil {
		return errors.New("ast: nil document")
	}
	if original == "" {
		return errEmptyOriginal
	}
	want := utf8.RuneCountInString(original)
	got, err := TextAfterAnchor(doc, anchorID, want)
	if err != nil {
		return err
	}
	if got != original {
		return fmt.Errorf("%w: anchor %q", ErrStaleAnchorText, anchorID)
	}

	site, _ := findAnchor(doc, anchorID) // found above
	parent := nodeAt(&doc.Doc, site.parent)
	old := parent.Content
	start := site.index + 1

	out := make([]Node, 0, len(old)+1)
	out = append(out, old[:start]...)
	left := want
	i := start
	firstMarks := old[start].Marks
	if proposed != "" {
		out = append(out, Node{Type: NodeText, Text: proposed, Marks: slices.Clone(firstMarks)})
	}
	for ; left > 0; i++ {
		rs := []rune(old[i].Text)
		if len(rs) <= left {
			left -= len(rs)
			continue
		}
		rest := old[i]
		rest.Text = string(rs[left:])
		out = append(out, rest)
		left = 0
	}
	out = append(out, old[i:]...)
	parent.Content = mergeText(out)
	return nil
}

// mergeText joins adjacent text nodes with identical marks and drops empty text nodes.
func mergeText(ns []Node) []Node {
	out := ns[:0:0]
	for _, n := range ns {
		if n.Type == NodeText && n.Text == "" {
			continue
		}
		if k := len(out) - 1; k >= 0 && n.Type == NodeText && out[k].Type == NodeText &&
			sameMarks(out[k].Marks, n.Marks) && len(out[k].Attrs) == 0 && len(n.Attrs) == 0 {
			out[k].Text += n.Text
			continue
		}
		out = append(out, n)
	}
	return out
}

// sameMarks reports whether a and b hold the same marks in the same order.
func sameMarks(a, b []Mark) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}
