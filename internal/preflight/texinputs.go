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
	// TeX is set for a file read by \input or \include. Such a file is TeX like the preamble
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

var texSourceTypes = []string{".tex", ".ltx", ".sty", ".cls", ".clo", ".def", ".cfg", ".tikz", ".pgf", ""}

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
// with a command PF-AST-004 checks (see AssetRule), following \input and \include into the files
// they name. Files are sorted by path, each once, and all of them resolve inside projectRoot. A
// reference that PF-AST-004 reports is left out: that error already stops the export.
//
// The diagnostics are PF-AST-004 errors for files that exist but cannot be read.
func CollectTexInputs(projectRoot, source string) ([]TexInput, []PreFlightDiagnostic) {
	r := &assetResolver{rootPath: projectRoot}
	defer r.close()

	found := map[string]*TexInput{}
	var diags []PreFlightDiagnostic
	for queue := []string{source}; len(queue) > 0; queue = queue[1:] {
		for _, ref := range texFileRefs(Lex(queue[0])) {
			if strings.Contains(ref.arg, "^^") {
				continue
			}
			file, st, _ := r.firstCandidate(texCandidates(ref.cmd, ref.arg))
			if st != resolveFound || !placeableType(ref.cmd, file) {
				continue
			}
			file = path.Clean(file)
			in := found[file]
			if in == nil {
				in = &TexInput{Path: file}
				found[file] = in
			}
			if in.TeX || (ref.cmd != `\input` && ref.cmd != `\include`) {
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
// generated files.
func inputClashes(inputs []TexInput, generated []string) []PreFlightDiagnostic {
	var out []PreFlightDiagnostic
	for _, in := range inputs {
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
