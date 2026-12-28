package preflight

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// AssetRule is PF-AST-004: every file the export reads must exist and
// resolve inside the project directory. Every finding is an error.
//
// It checks two sources:
//
//   - the assetPath of every bookImage node in Input.Docs. The path must
//     stay inside the project, be a clean path under assets/ as
//     fsutil.CheckAssetPath defines it (the exporter copies exactly the
//     paths that check accepts into the build workspace, see
//     exporter.BuildWorkspace.LinkAssets, and refuses the rest, so
//     "assets/./a.png", "assets//a.png" and `assets\a.png` are reported
//     here too) and name an existing regular file. Diagnostics carry the
//     document's file, nodes/<nodeId>.ast.json, and name the block;
//   - the literal file argument of `\includegraphics`, `\includepdf`
//     (pdfpages), `\input`, `\include` and `\addbibresource`, and the
//     literal file entries of `\includepdfmerge` (pdfpages), in
//     Input.Source, read with Lex, so references inside `%` comments and
//     verbatim material are ignored. `\includegraphics{x}` without an
//     extension tries x.pdf, x.png and x.jpg in that order;
//     `\includepdf{x}` tries x.pdf and then x, as pdfpages does on every
//     engine, even when x already ends in .pdf, and so does every file
//     entry of `\includepdfmerge` (see mergeEntries for which entries of
//     its list are files and which are page ranges); `\input{x}` and
//     `\include{x}` try x.tex and then x, unless x already ends in .tex;
//     `\addbibresource` is taken as is.
//     The first candidate that exists decides, as in TeX, so a candidate
//     that escapes the project is reported even when a later one exists
//     inside it. The primitive form `\input file` is read too. The build
//     places the file it finds (CollectTexInputs), so a file of a type it
//     does not place (texInputTypes) is reported. The commands of the
//     import package (importCommands) are read like `\input` and
//     `\include`, and Input.SearchDirs are searched too (see find). The
//     other commands that read a file as TeX (optionalReads) are checked
//     for its type only.
//
// Paths are resolved with fsutil.SafeJoin against Input.ProjectRoot, so a
// traversal, an absolute or rooted path, a Windows drive or UNC alias, a
// NUL byte or a symlink that resolves outside the project is reported as
// "outside project", and nothing outside the project is ever opened. A name
// that Windows reserves or changes ("com1.png", "a:b.png", "a.") is refused
// on every OS too, and is reported as a name problem (fsutil.NameError).
// Existence is then checked through an *os.Root on the project, which
// cannot follow a link out of it. A symlink whose target is an absolute
// path is refused by the *os.Root, and by the build, even when the target
// lies inside the project; it is reported with a request to use a
// relative symlink or a copy. A missing file, or one that is not a
// regular file, is reported as "not found".
//
// A TeX argument that is not literal text (it holds a control sequence, or
// a `#` macro parameter as in the body of a definition) cannot be resolved
// statically and is skipped: PF-DOC-006 rejects non-literal `\input` and
// `\include` arguments and the runtime sandbox is the boundary (D-21,
// D-22). An argument written with `^^` notation is reported as an error,
// because TeX decodes it to a path this rule cannot see. In an
// `\includepdfmerge` list only the entries that hold a control sequence are
// skipped, and those from the first `#` or `^^` on (see mergeEntries).
type AssetRule struct{}

// astRuleCode is the code of AssetRule.
const astRuleCode = "PF-AST-004"

// Suggestions attached to AssetRule findings.
const (
	astOutsideSuggestion = "place the file inside the project directory and refer to it by a project-relative path"
	astParentSuggestion  = `write the path without "..", from the project directory or from the folder of the file`
	astMissingSuggestion = "add the file to the project or correct the path"
	astAssetsSuggestion  = `move the image under the project's assets/ directory`
	astEncodedSuggestion = "write the file name as plain text, without ^^ notation"
	astCleanSuggestion   = `write the path as assets/<dir>/<file>, with "/" separators and no empty, "." or ".." segment`
	astNameSuggestion    = `rename the file or folder: no reserved name (such as con, nul or com1), no ":" and no dot or space at the end`
	astAbsLinkSuggestion = "replace the symlink with a relative symlink or with a copy of the file"
)

// astAbsLinkMsg is the message tail for a path that goes through a symlink
// whose target is absolute: the *os.Root, and the build, refuse to follow it.
const astAbsLinkMsg = "goes through the symlink %q, whose target is an absolute path, so the build refuses to follow it"

// astNameMsg is the message tail for a name that Windows reserves or changes.
const astNameMsg = "%s, so it does not work on Windows"

// astImageExtensions are the extensions tried, in order, for an
// `\includegraphics` file given without one (card contract).
var astImageExtensions = []string{".pdf", ".png", ".jpg"}

// astAssetsPrefix is the directory every bookImage assetPath must lie under.
const astAssetsPrefix = fsutil.AssetsDir + "/"

// Code returns "PF-AST-004".
func (AssetRule) Code() string { return astRuleCode }

// Check reports every missing or escaping file referenced by in.Docs and
// in.Source. The result is nil when every reference resolves.
func (AssetRule) Check(in Input) []PreFlightDiagnostic {
	r := in.files
	if r == nil {
		r = &assetResolver{rootPath: in.ProjectRoot}
		defer r.close()
	}

	var out []PreFlightDiagnostic
	for _, doc := range in.Docs {
		out = append(out, checkDocAssets(r, doc)...)
	}
	if in.Source != "" {
		out = append(out, checkTexFiles(r, in)...)
	}

	if len(out) == 0 {
		return nil
	}
	SortDiagnostics(out)
	return out
}

// checkDocAssets checks the assetPath of every bookImage in doc.
func checkDocAssets(r *assetResolver, doc ast.Document) []PreFlightDiagnostic {
	file := "nodes/" + doc.NodeID + ".ast.json"
	var out []PreFlightDiagnostic
	ast.Walk(doc.Doc, func(p []int, n ast.Node) bool {
		if n.Type != ast.NodeBookImage {
			return true
		}
		rel, ok := n.Attrs["assetPath"].(string)
		if !ok || rel == "" {
			return true // not an asset reference; AST validation reports it
		}
		at := fmt.Sprintf("bookImage at %s", nodePath(p))
		report := func(msg, sugg string) {
			out = append(out, PreFlightDiagnostic{
				RuleCode:   astRuleCode,
				Severity:   SeverityError,
				FilePath:   file,
				Message:    fmt.Sprintf("%s references %q, %s", at, rel, msg),
				Suggestion: sugg,
				AnchorID:   nearestAnchor(doc.Doc, p),
			})
		}
		st, err := r.resolve(rel)
		switch {
		case st == resolveOutside:
			report("which is outside project", astOutsideSuggestion)
		case st == resolveBadName:
			report("which "+fmt.Sprintf(astNameMsg, err), astNameSuggestion)
		case st == resolveAbsLink:
			report("which "+fmt.Sprintf(astAbsLinkMsg, r.absLink), astAbsLinkSuggestion)
		case !strings.HasPrefix(rel, astAssetsPrefix):
			report("which is not under assets/, so the exporter does not copy it", astAssetsSuggestion)
		case fsutil.CheckAssetPath(rel) != nil:
			report(`which is not a clean path under assets/ (an empty, "." or ".." segment, a backslash or a NUL byte), so the exporter refuses to copy it`,
				astCleanSuggestion)
		case st == resolveMissing:
			report("which is not found", astMissingSuggestion)
		case st == resolveError:
			report(fmt.Sprintf("which cannot be checked: %s", fsReason(err)), astMissingSuggestion)
		}
		return true
	})
	return out
}

// nodePath renders a Walk path the way AST validation names a node:
// doc.content[2].content[0].
func nodePath(p []int) string {
	var b strings.Builder
	b.WriteString("doc")
	for _, i := range p {
		fmt.Fprintf(&b, ".content[%d]", i)
	}
	return b.String()
}

// checkTexFiles checks the file arguments of the file-reading commands in
// in.Source.
func checkTexFiles(r *assetResolver, in Input) []PreFlightDiagnostic {
	var out []PreFlightDiagnostic
	for _, ref := range texFileRefs(Lex(in.Source)) {
		report := func(msg, sugg string) {
			out = append(out, PreFlightDiagnostic{
				RuleCode:   astRuleCode,
				Severity:   SeverityError,
				FilePath:   in.FilePath,
				Line:       ref.line,
				Column:     ref.col,
				Message:    msg,
				Suggestion: sugg,
			})
		}
		if strings.Contains(ref.arg, "^^") {
			report(fmt.Sprintf("%s file argument %q uses ^^ notation, so it cannot be confined to the project", ref.cmd, ref.arg),
				astEncodedSuggestion)
			continue
		}
		hits, cands, c, st, err := r.find(ref, ref.cmd, in.SearchDirs, true)
		switch st {
		case resolveFound:
			for _, h := range hits {
				if !placeableType(ref.cmd, h.file) {
					report(fmt.Sprintf("%s file %q has a type the build does not copy", ref.cmd, h.file),
						"use a file of one of these types: "+typesList(ref.cmd))
				}
			}
		case resolveMissing:
			report(fmt.Sprintf("%s file %q not found (tried %s)", ref.cmd, ref.arg, quoteList(cands)), astMissingSuggestion)
		case resolveOutside:
			report(fmt.Sprintf("%s file %q is outside project", ref.cmd, c), astOutsideSuggestion)
		case resolveParent:
			report(fmt.Sprintf("%s file %q goes through \"..\", which TeX refuses during the export", ref.cmd, c), astParentSuggestion)
		case resolveBadName:
			report(fmt.Sprintf("%s file %q "+astNameMsg, ref.cmd, c, err), astNameSuggestion)
		case resolveAbsLink:
			report(fmt.Sprintf("%s file %q "+astAbsLinkMsg, ref.cmd, c, r.absLink), astAbsLinkSuggestion)
		default:
			report(fmt.Sprintf("%s file %q cannot be checked: %s", ref.cmd, c, fsReason(err)), astMissingSuggestion)
		}
	}
	for _, ref := range optionalReads(in.Source) {
		hits, _, _, _, _ := r.find(ref, `\input`, in.SearchDirs, true)
		for _, h := range hits {
			if placeableType(`\input`, h.file) {
				continue
			}
			out = append(out, PreFlightDiagnostic{
				RuleCode:   astRuleCode,
				Severity:   SeverityError,
				FilePath:   in.FilePath,
				Line:       ref.line,
				Column:     ref.col,
				Message:    fmt.Sprintf("%s reads %q as TeX, but its type is not a TeX one", ref.cmd, h.file),
				Suggestion: "use a file of one of these types: " + typesList(`\input`),
			})
		}
	}
	return out
}

// firstCandidate resolves cands in order and returns the first one that is not missing, as TeX
// opens the first that exists, with its status. The status is resolveMissing when all are.
func (r *assetResolver) firstCandidate(cands []string) (string, resolveStatus, error) {
	for _, c := range cands {
		if st, err := r.resolve(c); st != resolveMissing {
			return c, st, err
		}
	}
	return "", resolveMissing, nil
}

// texHit is a file that a reference may read.
type texHit struct {
	file string // clean, project-relative
	dir  string // the folder it is imported from, for one of importCommands
}

// texPath is a path where TeX may look for a file, without the extensions it tries.
type texPath struct {
	path string
	dir  string // as texHit.dir
	also bool   // a place that no author has in mind: used, but not named when the file is missing
}

// searches returns the paths where TeX may look for ref, read as the command kind in a file with the
// search folders dirs; first adds the project directory. It splits over dirs: the paths for two sets
// of folders are those of the first, with first, and those of the second, without it.
//
// The import package keeps the folder a file is imported from in the search path of every command
// but \addbibresource, whose file Biber opens, and searches it before the project directory. So
// \import{a/}{f} reads a/a/f when there is one, and a/f otherwise.
func searches(ref texFileRef, kind string, dirs []string, first bool) []texPath {
	var out []texPath
	if first {
		dirs = append([]string{""}, dirs...)
	}
	im, isImport := importCommands[ref.cmd]
	for _, d := range dirs {
		p := joinTexPath(d, ref.arg)
		switch {
		case kind == `\addbibresource` && d != "":
		case !isImport:
			out = append(out, texPath{path: p})
		case im.sub: // d is the folder of the file, which ref.dir continues
			from := path.Join(d, ref.dir)
			out = append(out, texPath{path: p, dir: from}, texPath{joinTexPath(from, p), from, true})
		default:
			from := path.Clean(ref.dir)
			out = append(out, texPath{p, from, d != ""})
			if d == "" {
				out = append(out, texPath{joinTexPath(from, p), from, true})
			}
		}
	}
	return out
}

// find looks for the file of ref in the paths of searches, with the candidates of the command kind,
// and returns the file found in each, once. Which of them TeX opens depends on the order of nested
// imports and on the version of the import package, so the caller treats them all as read. When
// there is none, c, st and err are those of the first candidate that is not missing, as
// firstCandidate returns them, but resolveParent is preferred to resolveOutside. cands are the
// paths tried.
func (r *assetResolver) find(ref texFileRef, kind string, dirs []string, first bool) (hits []texHit, cands []string, c string, st resolveStatus, err error) {
	st = resolveMissing
	for _, s := range searches(ref, kind, dirs, first) {
		try := texCandidates(kind, s.path)
		if !s.also {
			cands = append(cands, try...)
		}
		file, fst, e := r.firstCandidate(try)
		if fst == resolveFound {
			h := texHit{path.Clean(file), s.dir}
			if !slices.Contains(hits, h) {
				hits = append(hits, h)
			}
			continue
		}
		if s.also {
			continue
		}
		if fst == resolveOutside && staysInside(file) {
			fst = resolveParent
		}
		if st == resolveMissing || st == resolveOutside && fst == resolveParent {
			c, st, err = file, fst, e
		}
	}
	if hits != nil {
		return hits, cands, "", resolveFound, nil
	}
	return nil, cands, c, st, err
}

// staysInside reports whether the path p, which SafeJoin refuses, is refused only for a ".."
// segment that does not leave the project.
func staysInside(p string) bool {
	return slices.Contains(strings.Split(p, "/"), "..") && fsutil.CheckRelPath(path.Clean(p)) == nil
}

// joinTexPath joins a folder and a file the way the import package does: with one slash, and
// nothing for an empty folder.
func joinTexPath(dir, file string) string {
	if dir == "" {
		return file
	}
	return strings.TrimSuffix(dir, "/") + "/" + file
}

// quoteList renders names as a comma-separated list of quoted strings.
func quoteList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(q, ", ")
}

// texCandidates returns the project-relative paths TeX tries, in order,
// for the file argument arg of cmd.
func texCandidates(cmd, arg string) []string {
	switch cmd {
	case `\includegraphics`:
		if path.Ext(arg) == "" {
			c := make([]string, len(astImageExtensions))
			for i, ext := range astImageExtensions {
				c[i] = arg + ext
			}
			return c
		}
	case `\includepdf`, `\includepdfmerge`:
		return []string{arg + ".pdf", arg}
	case `\input`, `\include`, `\import`, `\inputfrom`, `\subimport`, `\subinputfrom`, `\includefrom`, `\subincludefrom`:
		if !strings.HasSuffix(arg, ".tex") {
			return []string{arg + ".tex", arg}
		}
	}
	return []string{arg}
}

// texFileRef is one literal file argument of a file-reading command.
type texFileRef struct {
	cmd       string // the command, e.g. `\input`
	arg       string // the file argument, trimmed; after dir for one of importCommands
	dir       string // the folder argument of one of importCommands
	line, col int    // position of the command
}

// texFileRefs returns the literal file arguments of every
// `\includegraphics`, `\includepdf`, `\input`, `\include` and
// `\addbibresource`, and the literal file entries of every
// `\includepdfmerge`, in toks, in source order, and the files of
// importCommands. Non-literal arguments and `#` macro parameters are
// skipped.
func texFileRefs(toks []Token) []texFileRef {
	var refs []texFileRef
	for i, t := range toks {
		if t.Kind != Command {
			continue
		}
		switch t.Value {
		case `\includegraphics`, `\includepdf`, `\input`, `\include`, `\addbibresource`:
		case `\includepdfmerge`:
			for _, f := range mergeEntries(toks, i+1) {
				refs = append(refs, texFileRef{cmd: t.Value, arg: f, line: t.Line, col: t.Column})
			}
			continue
		default:
			if _, ok := importCommands[t.Value]; !ok {
				continue
			}
			dir, file, ok := importArgs(toks, i+1)
			if ok && file != "" && !strings.Contains(dir+file, "#") {
				refs = append(refs, texFileRef{cmd: t.Value, arg: joinTexPath(dir, file), dir: dir, line: t.Line, col: t.Column})
			}
			continue
		}
		arg, ok := fileArg(toks, i+1, t.Value)
		if !ok || arg == "" || strings.Contains(arg, "#") {
			continue
		}
		refs = append(refs, texFileRef{cmd: t.Value, arg: arg, line: t.Line, col: t.Column})
	}
	return refs
}

// fileArg reads the file argument of cmd, whose arguments start at
// toks[i]. Before the mandatory argument it skips what TeX skips (see
// skipArgSpace), the star of `\includegraphics*` and the optional
// arguments: up to two for `\includegraphics` (the old bounding-box form
// takes two) and one for `\includepdf` and `\addbibresource`. Braces nested in the argument
// are dropped, as in `{{fig.v2}.png}`. For `\input` without a brace group
// the primitive form is read: the file name runs up to the next space.
// ok is false when the argument is missing or holds a control sequence.
func fileArg(toks []Token, i int, cmd string) (arg string, ok bool) {
	i, rest, ok := argStart(toks, i, cmd)
	if !ok {
		return "", false
	}
	if rest != "" {
		if cmd != `\input` {
			return "", false
		}
		end := strings.IndexAny(rest, " \t\r\n")
		if end < 0 {
			end = len(rest)
		}
		return rest[:end], true
	}
	arg, _, ok = groupArg(toks, i)
	return arg, ok
}

// groupArg reads the literal text of the brace group that starts at toks[i], trimmed and without
// the braces nested in it, and returns the index after the group. ok is false when there is no
// group, or it holds a control sequence or never closes.
func groupArg(toks []Token, i int) (arg string, next int, ok bool) {
	if i >= len(toks) || toks[i].Kind != BeginGroup {
		return "", i, false
	}
	var b strings.Builder
	depth := 0
	for i++; i < len(toks); i++ {
		switch toks[i].Kind {
		case Text:
			b.WriteString(toks[i].Value)
		case Comment:
		case BeginGroup:
			depth++
		case EndGroup:
			if depth == 0 {
				return strings.TrimSpace(b.String()), i + 1, true
			}
			depth--
		default:
			return "", i, false
		}
	}
	return "", i, false
}

// importArgs reads the folder and the file of one of importCommands, whose arguments, after an
// optional star, start at toks[i].
func importArgs(toks []Token, i int) (dir, file string, ok bool) {
	i, rest := skipArgSpace(toks, i, "")
	if strings.HasPrefix(rest, "*") {
		i, rest = skipArgSpace(toks, i, rest[1:])
	}
	if rest != "" {
		return "", "", false
	}
	if dir, i, ok = groupArg(toks, i); !ok {
		return "", "", false
	}
	if i, rest = skipArgSpace(toks, i, ""); rest != "" {
		return "", "", false
	}
	file, _, ok = groupArg(toks, i)
	return dir, file, ok
}

// argStart skips, before the mandatory argument of cmd whose arguments
// start at toks[i], what TeX skips (see skipArgSpace), the star of
// `\includegraphics*` and the optional arguments: up to two for
// `\includegraphics` and one for `\includepdf`, `\includepdfmerge` and
// `\addbibresource`. It returns the index of the next unread token and the
// unread tail of the current Text token. ok is false when an optional
// argument never closes.
func argStart(toks []Token, i int, cmd string) (int, string, bool) {
	i, rest := skipArgSpace(toks, i, "")
	maxOpt := 0
	switch cmd {
	case `\includegraphics`:
		maxOpt = 2
		if strings.HasPrefix(rest, "*") {
			i, rest = skipArgSpace(toks, i, rest[1:])
		}
	case `\includepdf`, `\includepdfmerge`, `\addbibresource`:
		maxOpt = 1
	}
	for n := 0; n < maxOpt && strings.HasPrefix(rest, "["); n++ {
		var ok bool
		i, rest, ok = skipOptional(toks, i, rest[1:])
		if !ok {
			return i, "", false
		}
		i, rest = skipArgSpace(toks, i, rest)
	}
	return i, rest, true
}

// astPage matches a page number of an `\includepdfmerge` list, "last" or
// nothing.
var astPage = regexp.MustCompile(`^([0-9]*|last)$`)

// mergeEntries returns the file entries of the `\includepdfmerge` whose
// arguments start at toks[i], in order. Its mandatory argument is
// a comma-separated list `file[,pages][,file[,pages]]...`, read the way
// pdfpages reads it (\AM@readlist, \AM@range@or@docname):
//
//   - the list is split at its commas before any macro is expanded, so a
//     macro never adds an entry;
//   - an entry ends at its first space after the leading ones, as TeX reads
//     them: line breaks and tabs are spaces, U+00A0 is not. An empty entry is
//     a blank page;
//   - the first non-empty entry is always a file, even "1";
//   - a later entry is a page range when isPageRange says so, and a
//     file otherwise, so "../1-2" is a file.
//
// A comma or a space inside a brace group does not end the entry. TeX drops
// the braces around a whole entry, but looks for a space once more after each
// of the first two times: "{my f.pdf}" and "{{my f.pdf}}" are the file "my",
// "{{{my f.pdf}}}" is "my f.pdf". Braces around a part of a file name stay in
// it, and pdfpages then finds no file, so "{a}b" is returned as it is (LW-316).
//
// Comments are ignored, with the line break after them. An entry that holds a
// control sequence is skipped. It may be the first file or a blank page, so a
// later entry is then a file only when it is not a page range.
//
// Reading stops at the first entry that holds a `#`, which stands for any
// text, commas included, and after the first one that uses `^^` notation,
// which TeX may decode to a comma: that entry is returned only for the `^^`
// case, so checkTexFiles reports it. Nothing is returned when the argument is
// missing or never closes.
func mergeEntries(toks []Token, i int) []string {
	i, rest, ok := argStart(toks, i, `\includepdfmerge`)
	if !ok || rest != "" || i >= len(toks) || toks[i].Kind != BeginGroup {
		return nil
	}
	var (
		entries  []string
		e        strings.Builder // the entry being read, with entryMacro for each control sequence
		stopped  bool            // a `#` or ^^ entry ended the readable part
		haveFile bool            // a file, or a macro that may be one, came before
	)
	flush := func() {
		text := texSpaceRun.ReplaceAllString(e.String(), " ")
		raw := strings.Trim(notEntryText.Replace(text), " ")
		name := trimEntry(unbrace(text))
		e.Reset()
		switch {
		case stopped:
		case strings.Contains(raw, "#"):
			stopped = true
		case strings.Contains(raw, "^^"):
			entries = append(entries, raw)
			stopped = true
		case strings.Contains(name, entryMacro):
			haveFile = true
		case name == "":
		case !haveFile || !isPageRange(name):
			haveFile = true
			name = trimEntry(name)
			for unbrace(name) != name {
				name = unbrace(name)
			}
			if name != "" {
				entries = append(entries, name)
			}
		}
	}
	depth := 0
	for i++; i < len(toks); i++ {
		t := toks[i]
		switch t.Kind {
		case Text:
			text := t.Value
			if toks[i-1].Kind == Comment {
				// TeX drops the line break with the comment, and the spaces that start a line.
				text = strings.TrimLeft(text, texSpaces)
			}
			if depth > 0 {
				e.WriteString(text)
				continue
			}
			for k, p := range strings.Split(text, ",") {
				if k > 0 {
					flush()
				}
				e.WriteString(p)
			}
		case Comment:
		case BeginGroup:
			e.WriteByte('{')
			depth++
		case EndGroup:
			if depth == 0 {
				flush()
				return entries
			}
			e.WriteByte('}')
			depth--
		default:
			e.WriteString(entryMacro)
		}
	}
	return nil
}

// texSpaces are the characters that TeX reads as a space.
const texSpaces = " \t\r\n"

// texSpaceRun matches the characters that TeX reads as one space.
var texSpaceRun = regexp.MustCompile("[" + texSpaces + "]+")

// entryMacro stands for a control sequence in the text of an entry.
const entryMacro = `\`

// notEntryText drops what is not text from an entry.
var notEntryText = strings.NewReplacer("{", "", "}", "", entryMacro, "")

// topLevel returns the index of the first byte of s that is c and in no brace group, or -1.
// The braces of s are balanced.
func topLevel(s string, c byte) int {
	depth := 0
	for i := range len(s) {
		switch {
		case s[i] == '{':
			depth++
		case s[i] == '}':
			depth--
		case depth == 0 && s[i] == c:
			return i
		}
	}
	return -1
}

// unbrace returns s without the braces of the group that is all of it, as TeX does to a macro
// argument, or s when there is no such group.
func unbrace(s string) string {
	depth := 0
	for i := range len(s) {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth == 0 { // the end of a group, or text outside any
			if i > 0 && i == len(s)-1 {
				return s[1:i]
			}
			break
		}
	}
	return s
}

// trimEntry returns s, an entry in which each run of spaces is one " ", from its first character
// that is not a space to the space that follows, and without the braces around all of that
// (\AM@trim@space).
func trimEntry(s string) string {
	s = strings.TrimLeft(s, " ")
	if k := topLevel(s, ' '); k >= 0 {
		s = s[:k]
	}
	return unbrace(s)
}

// isPageRange reports whether pdfpages reads the entry s as a page range (\AM@checkrange): a page,
// "last" or nothing, optionally followed by "-" and a page, "last" or nothing, each in braces or
// not. "1", "3-5", "-", "2-" and "last-1" are ranges; "1-2-3", "a.pdf" and "../1-2" are not.
func isPageRange(s string) bool {
	first, last := s, ""
	if k := topLevel(s, '-'); k >= 0 {
		first, last = s[:k], s[k+1:]
	}
	return astPage.MatchString(unbrace(first)) && astPage.MatchString(unbrace(last))
}

// skipOptional skips an optional `[...]` argument whose opening bracket was
// already consumed; rest is the unread tail of the current Text token. It
// returns the index of the next unread token and the unread tail after the
// first `]` outside braces. ok is false when the bracket never closes.
func skipOptional(toks []Token, i int, rest string) (int, string, bool) {
	depth := 0
	for {
		if depth == 0 {
			if k := strings.IndexByte(rest, ']'); k >= 0 {
				return i, rest[k+1:], true
			}
		}
		if i >= len(toks) {
			return i, "", false
		}
		t := toks[i]
		i++
		rest = ""
		switch t.Kind {
		case BeginGroup:
			depth++
		case EndGroup:
			depth--
		case Text:
			rest = t.Value
		}
	}
}

// resolveStatus is the outcome of resolving one project-relative path.
type resolveStatus int

const (
	resolveFound   resolveStatus = iota // an existing regular file inside the project
	resolveMissing                      // inside the project, but not an existing regular file
	resolveOutside                      // resolves outside the project
	resolveParent                       // stays inside, but through a ".." segment (find only)
	resolveError                        // could not be checked
	resolveAbsLink                      // goes through a symlink with an absolute target (assetResolver.absLink)
	resolveBadName                      // refused for a name Windows reserves or changes (the error is a *fsutil.NameError)
)

// errNoProjectRoot is reported when Input.ProjectRoot is empty.
var errNoProjectRoot = errors.New("no project root to resolve it against")

// errProjectRootClosed is the resolveError cause when the project root cannot be opened.
var errProjectRootClosed = errors.New("project root cannot be opened")

// assetResolver resolves project-relative paths for one Check call, or for
// one run (Input.files): each path is looked up once. The *os.Root is
// opened on first use and closed by close. It is not safe for concurrent use.
type assetResolver struct {
	rootPath string
	root     *os.Root
	rootErr  error
	opened   bool
	absLink  string // the link found by the last resolveAbsLink result
	seen     map[string]resolved
}

// resolved is the result of resolve for one path.
type resolved struct {
	st      resolveStatus
	err     error
	absLink string
}

// resolve classifies rel, from the first lookup of it.
func (r *assetResolver) resolve(rel string) (resolveStatus, error) {
	got, ok := r.seen[rel]
	if !ok {
		got.st, got.err = r.lookup(rel)
		got.absLink = r.absLink
		if r.seen == nil {
			r.seen = map[string]resolved{}
		}
		r.seen[rel] = got
	}
	r.absLink = got.absLink
	return got.st, got.err
}

// lookup classifies rel. The containment check (fsutil.SafeJoin) always
// runs first; the file is then looked up through the *os.Root.
func (r *assetResolver) lookup(rel string) (resolveStatus, error) {
	if r.rootPath == "" {
		return resolveError, errNoProjectRoot
	}
	if _, err := fsutil.SafeJoin(r.rootPath, rel); err != nil {
		if ne, ok := errors.AsType[*fsutil.NameError](err); ok {
			return resolveBadName, ne
		}
		if errors.Is(err, fsutil.ErrPathTraversal) {
			return resolveOutside, nil
		}
		if isNotFound(err) {
			return resolveMissing, nil
		}
		return resolveError, err
	}
	if !r.opened {
		r.opened = true
		r.root, r.rootErr = os.OpenRoot(r.rootPath)
	}
	if r.rootErr != nil {
		return resolveError, errProjectRootClosed
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	info, err := r.root.Stat(clean)
	if err != nil {
		if isNotFound(err) {
			return resolveMissing, nil
		}
		if link, ok := r.absoluteLink(clean); ok {
			r.absLink = link
			return resolveAbsLink, nil
		}
		return resolveError, err
	}
	if !info.Mode().IsRegular() {
		return resolveMissing, nil
	}
	return resolveFound, nil
}

// maxLinks is how many symlinks absoluteLink follows, more than any system does.
const maxLinks = 255

// absoluteLink returns the first symlink on the way to the file at the
// cleaned relative path clean whose target is an absolute path, slash
// separated. It follows the relative links before it, so it is not always a
// prefix of clean. The *os.Root refuses to follow such a link even when the
// target lies inside the project (SafeJoin has already checked that it
// does); so does the build. Every lookup goes through the *os.Root.
func (r *assetResolver) absoluteLink(clean string) (string, bool) {
	const sep = string(filepath.Separator)
	dir, rest := ".", strings.Split(clean, sep)
	for links := 0; len(rest) > 0 && links < maxLinks; {
		p := filepath.Join(dir, rest[0])
		rest = rest[1:]
		info, err := r.root.Lstat(p)
		if err != nil {
			return "", false
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			dir = p
			continue
		}
		target, err := r.root.Readlink(p)
		if err != nil {
			return "", false
		}
		if filepath.IsAbs(target) || filepath.VolumeName(target) != "" || strings.HasPrefix(target, sep) {
			return filepath.ToSlash(p), true
		}
		rest = append(strings.Split(filepath.FromSlash(target), sep), rest...)
		links++
	}
	return "", false
}

// close releases the *os.Root, if one was opened.
func (r *assetResolver) close() {
	if r.root != nil {
		r.root.Close()
	}
}

// isNotFound reports whether err means the path does not exist, including
// a path that runs through a regular file used as a directory.
func isNotFound(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}
