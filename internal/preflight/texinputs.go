package preflight

import (
	"cmp"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// TexInput is one project file that a custom preamble reads, directly or through another file it
// reads. The build and the tex-bundle place it at Path, so the reference resolves there as it
// does from the project directory (LW-158).
type TexInput struct {
	// Path is the clean, slash-separated, project-relative path.
	Path string
	// TeX is set for a file read by \input, \include or another command of optionalReads. Such a file is TeX like the preamble
	// itself, so the preamble rules run on it too.
	TeX bool
	// Source is the content of a TeX file, and "" for any other file.
	Source string
}

// texInputTypes are the file extensions the build places for each command ("" is a name without
// one). It is an allowlist because the engine also finds files of the build directory by name: a
// luaotfload-main.lua there runs as Lua inside lualatex, whichever command brought it in.
var texInputTypes = map[string][]string{
	`\input`:           texSourceTypes,
	`\include`:         texSourceTypes,
	`\includegraphics`: {".pdf", ".png", ".jpg", ".jpeg", ".eps"},
	`\includepdf`:      {".pdf", ""},
	`\includepdfmerge`: {".pdf", ""},
	`\addbibresource`:  {".bib"},
}

var texSourceTypes = []string{".tex", ".ltx", ".sty", ".cls", ".clo", ".def", ".cfg", ".tikz", ".pgf", ".pdf_tex", ""}

// optionalReads returns the literal file arguments of every command of src that reads a file as
// TeX and that texFileRefs does not return at the same place: \InputIfFileExists, \@input,
// \@@input, \@iinput, \@input@, \openin, the expl3 \file_input, \file_get and \ior_open families,
// and any \input or \include that Lex hides in verbatim material. PF-DOC-006 accepts them with a
// literal name, so a file placed for \includegraphics or \addbibresource could be run through
// them unchecked. TeX goes on when some of these files are missing, so a missing one is no error.
//
// The source is read with LexRaw, as PF-DOC-006 does, but `%` comments are left out: the files of
// a commented-out line are not part of the book.
func optionalReads(src string) []texFileRef {
	type pos struct{ line, col int }
	comments := map[int]int{} // line -> column of its first comment
	toks := Lex(src)
	for _, t := range toks {
		if _, seen := comments[t.Line]; t.Kind == Comment && !seen {
			comments[t.Line] = t.Column
		}
	}
	strict := map[pos]bool{}
	for _, r := range texFileRefs(toks) {
		strict[pos{r.line, r.col}] = true
	}

	var out []texFileRef
	a := newDocAnalysis(src)
	for i, u := range a.us {
		if u.kind != uCmd || strict[pos{u.line, u.col}] {
			continue
		}
		if c, ok := comments[u.line]; ok && c <= u.col {
			continue
		}
		cmd, arg, ok := a.texRead(i)
		if ok {
			out = append(out, texFileRef{cmd: cmd, arg: arg, line: u.line, col: u.col})
		}
	}
	return out
}

// texRead returns the name and the literal file argument of the command at unit i when it is one
// that reads a file as TeX. ok is false for any other command and for an argument that is not
// literal, which PF-DOC-006 reports.
func (a *docAnalysis) texRead(i int) (cmd, arg string, ok bool) {
	cmd, at := a.commandName(i)
	bare, isFile := fileCommands[cmd]
	expl, _ := a.expl3Name(i)
	name := strings.TrimLeft(expl, "_")
	switch {
	case cmd == `\IfFileExists`: // does not read it
		return "", "", false
	case isFile:
	case cmd == `\openin`:
		if at, ok = a.literalStream(at); !ok {
			return "", "", false
		}
		if at = a.skipSpace(at); at < len(a.us) && isChar(a.us[at], '=') {
			at++
		}
		bare = true
	case isExplInput(expl), strings.HasPrefix(name, "file_get:"):
		cmd, at = `\`+expl, a.explNext(i, expl)
	case strings.HasPrefix(name, "ior_open:"):
		cmd, at = `\`+expl, a.explNext(i, expl)
		for at < len(a.us) && a.us[at].kind != uBegin { // the stream
			at++
		}
	default:
		return "", "", false
	}
	end, ok := a.fileArg(at, bare)
	if !ok {
		return "", "", false
	}
	var b strings.Builder
	for _, u := range a.us[at:end] {
		if u.kind == uChar {
			b.WriteRune(u.r)
		}
	}
	return cmd, strings.TrimSpace(b.String()), true
}

// placeableType reports whether the build places file when cmd reads it.
func placeableType(cmd, file string) bool {
	return slices.Contains(texInputTypes[cmd], strings.ToLower(path.Ext(file)))
}

// typesList names the extensions placed for cmd, for a suggestion.
func typesList(cmd string) string {
	var out []string
	for _, e := range texInputTypes[cmd] {
		if e != "" {
			out = append(out, e)
		}
	}
	return strings.Join(out, ", ")
}

// CollectTexInputs returns every project file that source, the text of a custom preamble, reads
// with a command PF-AST-004 checks (see AssetRule) or one of optionalReads, following those that
// read TeX into the files they name. Files are sorted by path, each once, and all of them resolve inside projectRoot. A
// reference that PF-AST-004 reports is left out: that error already stops the export.
//
// The diagnostics are PF-AST-004 errors for files that exist but cannot be read.
func CollectTexInputs(projectRoot, source string) ([]TexInput, []PreFlightDiagnostic) {
	r := &assetResolver{rootPath: projectRoot}
	defer r.close()

	found := map[string]*TexInput{}
	var diags []PreFlightDiagnostic
	for queue := []string{source}; len(queue) > 0; queue = queue[1:] {
		strict := texFileRefs(Lex(queue[0]))
		for i, ref := range append(strict, optionalReads(queue[0])...) {
			if strings.Contains(ref.arg, "^^") {
				continue
			}
			kind := ref.cmd // the command whose candidates and types apply
			if i >= len(strict) || kind == `\include` {
				kind = `\input`
			}
			file, st, _ := r.firstCandidate(texCandidates(kind, ref.arg))
			if st != resolveFound || !placeableType(kind, file) {
				continue
			}
			file = path.Clean(file)
			in := found[file]
			if in == nil {
				in = &TexInput{Path: file}
				found[file] = in
			}
			if in.TeX || kind != `\input` {
				continue
			}
			in.TeX = true
			data, err := r.root.ReadFile(filepath.FromSlash(file))
			if err != nil {
				diags = append(diags, PreFlightDiagnostic{
					RuleCode:   astRuleCode,
					Severity:   SeverityError,
					FilePath:   file,
					Message:    fmt.Sprintf("%s file %q cannot be read: %s", ref.cmd, file, fsReason(err)),
					Suggestion: astMissingSuggestion,
				})
				continue
			}
			in.Source = string(data)
			queue = append(queue, in.Source)
		}
	}

	out := make([]TexInput, 0, len(found))
	for _, in := range found {
		out = append(out, *in)
	}
	slices.SortFunc(out, func(a, b TexInput) int { return cmp.Compare(a.Path, b.Path) })
	return out, diags
}

// InputNameClash returns the generated file that the project file p would replace, or be replaced
// by, in the build directory, and "" when there is none. generated holds the names of the files
// the export writes at the top of that directory: the preamble and the unit bodies. A top-level
// <unit>.pdf clashes too, as the engine writes its output there. Names are compared
// case-insensitively, as on case-insensitive file systems.
func InputNameClash(p string, generated []string) string {
	top, _, nested := strings.Cut(p, "/")
	for _, g := range generated {
		if strings.EqualFold(top, g) ||
			(!nested && strings.EqualFold(p, strings.TrimSuffix(g, ".tex")+".pdf")) {
			return g
		}
	}
	return ""
}

// inputClashes reports, as PF-AST-004 errors, the inputs that cannot be placed next to the
// generated files, or next to each other: two names that differ only in case are one file on
// Windows and macOS.
func inputClashes(inputs []TexInput, generated []string) []PreFlightDiagnostic {
	var out []PreFlightDiagnostic
	seen := map[string]string{}
	for _, in := range inputs {
		low := strings.ToLower(in.Path)
		if other, dup := seen[low]; dup {
			out = append(out, PreFlightDiagnostic{
				RuleCode:   astRuleCode,
				Severity:   SeverityError,
				FilePath:   in.Path,
				Message:    fmt.Sprintf("the custom preamble reads %q and %q, which differ only in upper and lower case", other, in.Path),
				Suggestion: "write the name the same way everywhere, or rename one of the files",
			})
		}
		seen[low] = in.Path
		if g := InputNameClash(in.Path, generated); g != "" {
			out = append(out, PreFlightDiagnostic{
				RuleCode:   astRuleCode,
				Severity:   SeverityError,
				FilePath:   in.Path,
				Message:    fmt.Sprintf("the custom preamble reads %q, whose name the export needs for its own %q", in.Path, g),
				Suggestion: "rename the file or move it to another folder, and update the preamble",
			})
		}
	}
	return out
}
