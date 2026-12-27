package exporter

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// A font that the engine cannot use stops the run with an error the author never sees: the export
// only said that the engine stopped (LW-148). The engine's own answer is the only reliable one. A
// lookup before the run, with fc-list for example, also finds system fonts, which the isolated run
// cannot read (ADR-0002 §7), and the engines differ in case and spaces. So the error is recognised
// in the log.

// ErrTexFont is the TexError.Kind of a run that stopped because of a font.
var ErrTexFont = errors.New("exporter: the font cannot be used")

var (
	// fontMissingRE is the fontspec error. The log wraps it at spaces, each new line starting with
	// "(fontspec)".
	fontMissingRE = regexp.MustCompile(`Package fontspec Error: The font "([^"]+)" cannot be found\.`)
	fontWrapRE    = regexp.MustCompile(`\s*\n\(fontspec\)\s*`)
	// fontUnusable is the LuaTeX error for a font found in a type it cannot embed, without spaces:
	// the log breaks lines anywhere in it.
	fontUnusable = "couldnotunderstandType1font"
)

const fontAdvice = `The export uses the fonts of the TeX installation, such as "TeX Gyre Pagella"; ` +
	`a font installed only on this computer may not be available to it`

// explainFontError gives err, the error of a TeX run of profile p with the given log, a diagnostic
// that names the font when the run stopped because of one. Any other error is returned as it is.
func explainFontError(err error, log string, p workspace.ExportProfile) error {
	var te *TexError
	if !errors.As(err, &te) || te.Kind != nil {
		return err
	}
	mainFont, _ := p.PreambleValues[solver.CoreMainFontID].(string)
	if p.PreambleSource == workspace.PreambleSourceCustomFile {
		mainFont = ""
	}
	var diag string
	if m := fontMissingRE.FindStringSubmatch(fontWrapRE.ReplaceAllString(log, " ")); m != nil {
		what := fmt.Sprintf("the font %q", m[1])
		if sameFont(mainFont, m[1]) {
			what = fmt.Sprintf("the main font %q", mainFont)
		}
		diag = what + " was not found. Check the name, with its capital letters. " + fontAdvice
	} else if strings.Contains(withoutSpaces(log), fontUnusable) {
		what := "a font"
		if mainFont != "" {
			what = fmt.Sprintf("the main font %q", mainFont)
		}
		diag = what + " is not in a format this engine can use. Choose another font. " + fontAdvice
	} else {
		return err
	}
	out := *te
	out.Kind, out.Diagnostic = ErrTexFont, diag
	return &out
}

// sameFont reports whether logged, a font name from the log, is name: luaotfload logs it without
// spaces, and fontspec without a font file's extension.
func sameFont(name, logged string) bool {
	name, logged = withoutSpaces(name), withoutSpaces(logged)
	return name != "" && (strings.EqualFold(name, logged) || strings.EqualFold(strings.TrimSuffix(name, path.Ext(name)), logged))
}

func withoutSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}
