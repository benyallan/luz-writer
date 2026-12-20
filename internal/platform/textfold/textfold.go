// Package textfold wraps golang.org/x/text for the rest of the app: Unicode caseless keys and
// compatibility decomposition (ADR-0001 #8). Other packages use it instead of importing x/text.
package textfold

import (
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// CaselessKey returns the Unicode canonical caseless match key NFC(Fold(NFD(s))): strings that
// differ only in case or canonical normalisation share one key. "é" precomposed and "e"+U+0301
// get the same key, and so do "ß" and "SS".
func CaselessKey(s string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFD.String(s)))
}

// Decompose returns the NFKD compatibility decomposition of s: "ế" becomes "e" and two
// combining marks, "Ａ" becomes "A" and "ﬁ" becomes "fi".
func Decompose(s string) string {
	return norm.NFKD.String(s)
}
