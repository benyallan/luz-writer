package workspace

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/benyallan/luz-writer/internal/platform/textfold"
)

// MaxSlugLength is the maximum length, in bytes, of a slug produced by
// Slugify or UniqueSlug. Slugs are pure ASCII, so bytes equal characters.
const MaxSlugLength = 64

// fallbackSlug is returned by Slugify when the title has no usable letters
// or digits.
const fallbackSlug = "untitled"

// Slugify turns a title into a deterministic kebab-case slug (D-12): letters
// are folded to ASCII (é→e, ç→c, ß→ss, ế→e, ǅ→dz, Ａ→a), decimal digits of any
// script become 0-9 (٣→3), lowercased, every run of other
// characters becomes a single dash, leading and trailing dashes are removed,
// and the result is cut to MaxSlugLength. It returns "untitled" when nothing
// is left.
func Slugify(title string) string {
	var b strings.Builder
	pendingDash := false
	for _, r := range title {
		if unicode.Is(unicode.Mn, r) {
			// Combining marks (decomposed accents) fold to nothing.
			continue
		}
		folded := foldRune(unicode.ToLower(r))
		if folded == "" {
			pendingDash = true
			continue
		}
		if pendingDash && b.Len() > 0 {
			b.WriteByte('-')
		}
		pendingDash = false
		b.WriteString(folded)
	}
	return finishSlug(b.String(), MaxSlugLength)
}

// UniqueSlug returns base when it is not in taken; otherwise the first of
// base-2, base-3, … that is not taken. When a suffixed candidate would exceed
// MaxSlugLength, base is shortened so the suffix still fits. taken is only
// read; the caller records the returned slug.
func UniqueSlug(base string, taken map[string]bool) string {
	if !taken[base] {
		return base
	}
	for n := 2; ; n++ {
		suffix := "-" + strconv.Itoa(n)
		candidate := shortenSlug(base, MaxSlugLength-len(suffix)) + suffix
		if !taken[candidate] {
			return candidate
		}
	}
}

// slugPattern is the shape of a slug that Slugify gives.
var slugPattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// CheckSlug returns an error unless slug has the shape Slugify gives: lowercase ASCII letters and
// digits, in groups joined by single dashes, MaxSlugLength at most. The hints of the export profile
// editor (profileProblems in frontend/src/stores/exportProfiles.ts) follow the same rule; both
// sides test it with testdata/slug_rule.json (LW-224).
//
// ValidateManifest does not call it, so that a project whose manifest already holds another slug
// still opens and exports. It is checked when the author saves.
func CheckSlug(slug string) error {
	switch {
	case slug == "":
		return errors.New("must not be empty")
	case !slugPattern.MatchString(slug):
		return fmt.Errorf("must have only lowercase letters, digits and single dashes between them, got %q", slug)
	case len(slug) > MaxSlugLength:
		return fmt.Errorf("must have at most %d characters, got %d", MaxSlugLength, len(slug))
	}
	return nil
}

// finishSlug cuts s to max bytes, trims dashes and applies the fallback.
func finishSlug(s string, max int) string {
	s = shortenSlug(s, max)
	if s == "" {
		return fallbackSlug
	}
	return s
}

// shortenSlug cuts an ASCII slug to at most max bytes and drops dashes left
// dangling at either end.
func shortenSlug(s string, max int) string {
	if max < 0 {
		max = 0
	}
	if len(s) > max {
		s = s[:max]
	}
	return strings.Trim(s, "-")
}

// foldRune maps a lowercase rune to its ASCII slug form: the rune itself for
// [a-z0-9], a transliteration from latinFold, the value of a Unicode decimal
// digit, or else the fold of its NFKD compatibility decomposition with
// combining marks dropped (Latin Extended-B and Additional, fullwidth forms,
// LW-122). Anything left is "" (a separator).
func foldRune(r rune) string {
	if s, ok := foldSimple(r); ok {
		return s
	}
	d := textfold.Decompose(string(r))
	if d == string(r) {
		return ""
	}
	var b strings.Builder
	for _, p := range d {
		if unicode.Is(unicode.Mn, p) {
			continue
		}
		s, ok := foldSimple(unicode.ToLower(p))
		if !ok {
			return ""
		}
		b.WriteString(s)
	}
	return b.String()
}

// foldSimple folds r without decomposing it: [a-z0-9], latinFold, and Unicode
// decimal digits. ok is false when none applies.
func foldSimple(r rune) (string, bool) {
	if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
		return string(r), true
	}
	if s, ok := latinFold[r]; ok {
		return s, true
	}
	if unicode.IsDigit(r) {
		return string('0' + digitValue(r)), true
	}
	return "", false
}

// digitValue returns the value of a Unicode decimal digit (category Nd). Unicode
// encodes every decimal digit in contiguous runs ordered 0..9 (a stability
// guarantee), and some runs follow each other (the mathematical digits), so the
// value is the distance from the start of the run of digits, modulo 10.
func digitValue(r rune) rune {
	start := r
	for unicode.IsDigit(start - 1) {
		start--
	}
	return (r - start) % 10
}

// latinFold covers the lowercase letters of Latin-1 Supplement and Latin
// Extended-A. Callers lowercase before lookup.
var latinFold = map[rune]string{
	'à': "a", 'á': "a", 'â': "a", 'ã': "a", 'ä': "a", 'å': "a", 'ā': "a", 'ă': "a", 'ą': "a",
	'æ': "ae",
	'ç': "c", 'ć': "c", 'ĉ': "c", 'ċ': "c", 'č': "c",
	'ď': "d", 'đ': "d", 'ð': "d",
	'è': "e", 'é': "e", 'ê': "e", 'ë': "e", 'ē': "e", 'ĕ': "e", 'ė': "e", 'ę': "e", 'ě': "e",
	'ĝ': "g", 'ğ': "g", 'ġ': "g", 'ģ': "g",
	'ĥ': "h", 'ħ': "h",
	'ì': "i", 'í': "i", 'î': "i", 'ï': "i", 'ĩ': "i", 'ī': "i", 'ĭ': "i", 'į': "i", 'ı': "i",
	'ĳ': "ij",
	'ĵ': "j",
	'ķ': "k", 'ĸ': "k",
	'ĺ': "l", 'ļ': "l", 'ľ': "l", 'ŀ': "l", 'ł': "l",
	'ñ': "n", 'ń': "n", 'ņ': "n", 'ň': "n", 'ŉ': "n", 'ŋ': "n",
	'ò': "o", 'ó': "o", 'ô': "o", 'õ': "o", 'ö': "o", 'ø': "o", 'ō': "o", 'ŏ': "o", 'ő': "o",
	'œ': "oe",
	'ŕ': "r", 'ŗ': "r", 'ř': "r",
	'ś': "s", 'ŝ': "s", 'ş': "s", 'š': "s", 'ſ': "s",
	'ß': "ss",
	'ţ': "t", 'ť': "t", 'ŧ': "t",
	'þ': "th",
	'ù': "u", 'ú': "u", 'û': "u", 'ü': "u", 'ũ': "u", 'ū': "u", 'ŭ': "u", 'ů': "u", 'ű': "u", 'ų': "u",
	'ŵ': "w",
	'ý': "y", 'ÿ': "y", 'ŷ': "y",
	'ź': "z", 'ż': "z", 'ž': "z",
}
