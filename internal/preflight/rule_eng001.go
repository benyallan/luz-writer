package preflight

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// EngineCompatRule is PF-ENG-001: it reports packages, commands and
// characters in TeX source that the profile's engine cannot handle.
//
//   - an engine without the opentype_fonts capability (pdflatex):
//     `\usepackage` / `\RequirePackage` of fontspec, unicode-math or
//     polyglossia, and the commands `\fontspec`, `\newfontfamily`,
//     `\setmainfont`, `\setsansfont` and `\setmonofont` (D-34);
//   - an engine without the lua_scripting capability (pdflatex, xelatex):
//     the luacode package, its environments `luacode` and `luacode*`, and
//     `\directlua` (D-34);
//   - lualatex and xelatex: inputenc (any options) and fontenc when it
//     selects T1 (explicitly or by default, with no options), because
//     fontspec handles encoding on Unicode engines;
//   - an engine without the native_utf8 capability (pdflatex): text with
//     CJK characters or emoji, which LaTeX's utf8 input encoding never
//     sets up, so the export fails before TeX instead of stopping on a
//     fatal "Unicode character not set up" error. One diagnostic per line,
//     at the first such character. The check is skipped when the source
//     loads CJK or CJKutf8 (which typeset CJK on pdflatex; a stray emoji
//     outside a CJK environment is then left to TeX), the bodies of `CJK`
//     and `CJK*` environments are never checked, and characters
//     the source declares with `\newunicodechar` or
//     `\DeclareUnicodeCharacter` are exempt everywhere, the declaration
//     included;
//   - an unknown engine ID: one error and nothing else. An empty ID selects
//     the default engine, as the solver does.
//
// The source is read with Lex, so matches inside `%` comments are ignored.
// Verbatim material is still typeset, so its characters are checked; the
// body of a `comment` environment is not typeset, so it is not.
// Every finding is an error.
type EngineCompatRule struct{}

// engRuleCode is the code of EngineCompatRule.
const engRuleCode = "PF-ENG-001"

// engEncodingSuggestion is the suggestion for inputenc/fontenc on a
// Unicode engine (card contract).
const engEncodingSuggestion = "remove: fontspec handles encoding"

// Code returns "PF-ENG-001".
func (EngineCompatRule) Code() string { return engRuleCode }

// Check reports every incompatibility of in.Source with in.EngineID. The
// diagnostics are ordered by position and the result is nil when the
// source is clean.
func (EngineCompatRule) Check(in Input) []PreFlightDiagnostic {
	reg := engines.DefaultRegistry()
	eng := reg.Default()
	if in.EngineID != "" {
		var err error
		eng, err = reg.Get(in.EngineID)
		if err != nil {
			return []PreFlightDiagnostic{{
				RuleCode: engRuleCode,
				Severity: SeverityError,
				FilePath: in.FilePath,
				Message:  fmt.Sprintf("unknown engine %q", in.EngineID),
			}}
		}
	}

	var out []PreFlightDiagnostic
	report := func(line, col int, msg, sugg string) {
		out = append(out, PreFlightDiagnostic{
			RuleCode:   engRuleCode,
			Severity:   SeverityError,
			FilePath:   in.FilePath,
			Line:       line,
			Column:     col,
			Message:    msg,
			Suggestion: sugg,
		})
	}

	openType := eng.Has(engines.CapOpenTypeFonts)
	lua := eng.Has(engines.CapLuaScripting)
	reportFonts := func(t Token, what string) {
		report(t.Line, t.Column,
			fmt.Sprintf("%s needs OpenType fonts (lualatex or xelatex), which %s cannot load", what, eng.ID),
			"use lualatex or xelatex, or remove "+what)
	}
	reportLua := func(t Token, what string) {
		report(t.Line, t.Column,
			fmt.Sprintf("%s needs Lua (lualatex), which %s cannot run", what, eng.ID),
			"use lualatex, or remove "+what)
	}
	unicodeEngine := eng.ID == engines.EngineLuaLaTeX || eng.ID == engines.EngineXeLaTeX
	checkChars := !eng.Has(engines.CapNativeUTF8)

	toks := Lex(in.Source)
	var declared map[rune]bool
	if checkChars {
		var cjk bool
		cjk, declared = unicodeSetup(toks)
		checkChars = !cjk
	}
	lastCharLine := 0  // last line with a character diagnostic
	inComment := false // inside a `comment` environment body
	cjkDepth := 0      // nesting of `CJK` / `CJK*` environments
	for i, t := range toks {
		switch t.Kind {
		case Command:
			switch t.Value {
			case `\begin`, `\end`:
				if _, names, ok := packageArgs(toks, i+1); ok && len(names) == 1 {
					begin := t.Value == `\begin`
					switch names[0] {
					case "comment":
						inComment = begin
					case "CJK", "CJK*":
						if begin {
							cjkDepth++
						} else if cjkDepth > 0 {
							cjkDepth--
						}
					case "luacode", "luacode*":
						if begin && !lua {
							reportLua(t, `\begin{`+names[0]+`}`)
						}
					}
				}
			case `\usepackage`, `\RequirePackage`:
				opts, names, ok := packageArgs(toks, i+1)
				if !ok {
					continue
				}
				for _, name := range names {
					switch {
					case !openType && (name == "fontspec" || name == "unicode-math" || name == "polyglossia"):
						reportFonts(t, name)
					case !lua && name == "luacode":
						reportLua(t, name)
					case unicodeEngine && name == "inputenc":
						report(t.Line, t.Column,
							fmt.Sprintf("package inputenc must not be loaded on %s", eng.ID),
							engEncodingSuggestion)
					case unicodeEngine && name == "fontenc" && selectsT1(opts):
						report(t.Line, t.Column,
							fmt.Sprintf("fontenc with T1 encoding must not be loaded on %s", eng.ID),
							engEncodingSuggestion)
					}
				}
			case `\fontspec`, `\newfontfamily`, `\setmainfont`, `\setsansfont`, `\setmonofont`:
				if !openType {
					reportFonts(t, t.Value)
				}
			case `\directlua`:
				if !lua {
					reportLua(t, t.Value)
				}
			}
		case Text:
			if checkChars && !inComment && cjkDepth == 0 {
				checkUnsetChars(t, eng.ID, declared, &lastCharLine, report)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	SortDiagnostics(out)
	return out
}

// unicodeSetup scans toks for the ways a pdflatex source sets up
// characters beyond the kernel's utf8 definitions: cjk is true when it
// loads the CJK or CJKutf8 package, and declared holds every character
// given to `\newunicodechar{<char>}` or `\DeclareUnicodeCharacter{<hex>}`.
// Order does not matter: a declaration anywhere in the source exempts the
// character everywhere.
func unicodeSetup(toks []Token) (cjk bool, declared map[rune]bool) {
	declared = map[rune]bool{}
	for i, t := range toks {
		if t.Kind != Command {
			continue
		}
		switch t.Value {
		case `\usepackage`, `\RequirePackage`:
			if _, names, ok := packageArgs(toks, i+1); ok {
				for _, n := range names {
					if n == "CJK" || n == "CJKutf8" {
						cjk = true
					}
				}
			}
		case `\newunicodechar`:
			if _, args, ok := packageArgs(toks, i+1); ok {
				for _, a := range args {
					for _, r := range a {
						declared[r] = true
					}
				}
			}
		case `\DeclareUnicodeCharacter`:
			if _, args, ok := packageArgs(toks, i+1); ok && len(args) == 1 {
				if v, err := strconv.ParseUint(args[0], 16, 32); err == nil {
					declared[rune(v)] = true
				}
			}
		}
	}
	return cjk, declared
}

// packageArgs reads the `[options]{names}` arguments of a package-loading
// command whose arguments start at toks[i]. Spaces, at most one line break
// (TeX's skipping of spaces between arguments) and comments may come
// before each argument. It returns the raw options text and the trimmed,
// comma-separated package names. ok is false when the names argument is
// missing or not literal text (a command inside it), as nothing can be
// matched then.
func packageArgs(toks []Token, i int) (opts string, names []string, ok bool) {
	i, rest := skipArgSpace(toks, i, "")
	if strings.HasPrefix(rest, "[") {
		// Collect the options up to the first `]` outside braces.
		var b strings.Builder
		s := rest[1:]
		depth := 0
		closed := false
		for !closed {
			for k := 0; k < len(s); k++ {
				if s[k] == ']' && depth == 0 {
					rest = s[k+1:]
					closed = true
					break
				}
				b.WriteByte(s[k])
			}
			if closed {
				break
			}
			if i >= len(toks) {
				return "", nil, false
			}
			t := toks[i]
			i++
			switch t.Kind {
			case BeginGroup:
				depth++
				b.WriteByte('{')
				s = ""
			case EndGroup:
				depth--
				b.WriteByte('}')
				s = ""
			case Text:
				s = t.Value
			case Command:
				b.WriteString(t.Value)
				s = ""
			default:
				s = ""
			}
		}
		opts = b.String()
		i, rest = skipArgSpace(toks, i, rest)
	}
	if rest != "" || i >= len(toks) || toks[i].Kind != BeginGroup {
		return "", nil, false
	}
	i++
	var b strings.Builder
	for ; i < len(toks); i++ {
		switch toks[i].Kind {
		case Text:
			b.WriteString(toks[i].Value)
		case Comment:
		case EndGroup:
			for _, n := range strings.Split(b.String(), ",") {
				if n = strings.TrimSpace(n); n != "" {
					names = append(names, n)
				}
			}
			return opts, names, true
		default:
			return "", nil, false
		}
	}
	return "", nil, false
}

// skipArgSpace skips the space TeX ignores before a macro argument:
// spaces, tabs, comments and at most one line break. rest is the unread
// tail of the previous Text token (empty when none); it is consumed first.
// The result is the index of the next unread token and the unread tail of
// the last Text token read ("" when it was consumed entirely).
func skipArgSpace(toks []Token, i int, rest string) (int, string) {
	breaks := 0
	for {
		for len(rest) > 0 {
			c := rest[0]
			switch {
			case c == ' ' || c == '\t':
				rest = rest[1:]
			case c == '\r' || c == '\n':
				if breaks == 1 {
					return i, rest
				}
				breaks++
				if strings.HasPrefix(rest, "\r\n") {
					rest = rest[2:]
				} else {
					rest = rest[1:]
				}
			default:
				return i, rest
			}
		}
		if i >= len(toks) {
			return i, ""
		}
		switch toks[i].Kind {
		case Text:
			rest = toks[i].Value
			i++
		case Comment:
			i++
		default:
			return i, ""
		}
	}
}

// selectsT1 reports whether fontenc options select the T1 encoding. With
// no options fontenc loads T1 by default.
func selectsT1(opts string) bool {
	seen := false
	for _, o := range strings.Split(opts, ",") {
		o = strings.TrimSpace(o)
		if o == "" {
			continue
		}
		seen = true
		if o == "T1" {
			return true
		}
	}
	return !seen
}

// checkUnsetChars reports the first character of each line of the Text
// token t that pdflatex's utf8 input encoding never sets up and that is
// not in declared. *lastLine is
// the last line already reported, shared across tokens so that each line
// gets at most one diagnostic.
func checkUnsetChars(t Token, engineID string, declared map[rune]bool, lastLine *int, report func(line, col int, msg, sugg string)) {
	line, col := t.Line, t.Column
	s := t.Value
	for k := 0; k < len(s); {
		r, n := utf8.DecodeRuneInString(s[k:])
		switch {
		case r == '\r':
			line++
			col = 1
			if strings.HasPrefix(s[k:], "\r\n") {
				n = 2
			}
		case r == '\n':
			line++
			col = 1
		default:
			if line != *lastLine && r != utf8.RuneError && unsetInPDFLaTeX(r) && !declared[r] {
				*lastLine = line
				report(line, col,
					fmt.Sprintf("character %U %q cannot be typeset by %s", r, r, engineID),
					"use lualatex or xelatex, or remove the character")
			}
			if r == utf8.RuneError && n == 1 {
				col++
			} else {
				col += utf16Len(r)
			}
		}
		k += n
	}
}

// utf16Len is the number of UTF-16 code units of r (D-19).
func utf16Len(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

// unsetInPDFLaTeX reports whether r is a CJK character or an emoji. LaTeX's
// utf8 input encoding defines none of them for pdflatex (with T1/TS1 or any
// other standard font encoding), so they stop the run with a fatal error.
// Other scripts (Greek, Cyrillic, ...) work when the preamble loads the
// matching font encoding, so they are left to TeX.
func unsetInPDFLaTeX(r rune) bool {
	switch {
	case r >= 0x10000:
		// Supplementary planes: emoji and pictographs, CJK extensions,
		// mathematical alphanumerics; none is set up by utf8.
		return true
	case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo):
		return true
	case r >= 0x2E80 && r <= 0x2FDF, // CJK and Kangxi radicals
		// CJK symbols and punctuation, except 〈 〉, which the kernel
		// defines as \textlangle and \textrangle (utf8enc.dfu, ts1enc.dfu).
		r >= 0x3000 && r <= 0x303F && r != 0x3008 && r != 0x3009,
		r >= 0x3190 && r <= 0x31FF, // Kanbun, CJK strokes, Katakana ext.
		r >= 0x3200 && r <= 0x33FF, // enclosed CJK, CJK compatibility
		r >= 0xF900 && r <= 0xFAFF, // CJK compatibility ideographs
		r >= 0xFE30 && r <= 0xFE4F, // CJK compatibility forms
		r >= 0xFF00 && r <= 0xFFEF: // halfwidth and fullwidth forms
		return true
	case r >= 0x2600 && r <= 0x27BF && r != 0x266A, // misc symbols, dingbats (♪ is in TS1)
		r >= 0x2B00 && r <= 0x2BFF, // misc symbols and arrows (⭐, ⬛)
		r == 0x231A || r == 0x231B, // ⌚ ⌛
		r >= 0x23E9 && r <= 0x23FA, // ⏩ .. ⏺
		r >= 0xFE00 && r <= 0xFE0F, // variation selectors (emoji presentation)
		r == 0x200D,                // zero width joiner (emoji sequences)
		r == 0x20E3:                // combining enclosing keycap
		return true
	}
	return false
}
