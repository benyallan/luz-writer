package preflight

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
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
//     (pdfpages), `\input`, `\include` and `\addbibresource` in
//     Input.Source, read with Lex, so references inside `%` comments and
//     verbatim material are ignored. `\includegraphics{x}` without an
//     extension tries x.pdf, x.png and x.jpg in that order;
//     `\includepdf{x}` tries x.pdf and then x, as pdfpages does on every
//     engine, even when x already ends in .pdf; `\input{x}` and
//     `\include{x}` try x.tex and then x, unless x already ends in .tex;
//     `\addbibresource` is taken as is.
//     The first candidate that exists decides, as in TeX, so a candidate
//     that escapes the project is reported even when a later one exists
//     inside it. The primitive form `\input file` is read too.
//
// Paths are resolved with fsutil.SafeJoin against Input.ProjectRoot, so a
// traversal, an absolute or rooted path, a Windows drive or UNC alias, a
// NUL byte or a symlink that resolves outside the project is reported as
// "outside project", and nothing outside the project is ever opened.
// Existence is then checked through an *os.Root on the project, which
// cannot follow a link out of it. A missing file, or one that is not a
// regular file, is reported as "not found".
//
// A TeX argument that is not literal text (it holds a control sequence, or
// a `#` macro parameter as in the body of a definition) cannot be resolved
// statically and is skipped: PF-DOC-006 rejects non-literal `\input` and
// `\include` arguments and the runtime sandbox is the boundary (D-21,
// D-22). An argument written with `^^` notation is reported as an error,
// because TeX decodes it to a path this rule cannot see.
type AssetRule struct{}

// astRuleCode is the code of AssetRule.
const astRuleCode = "PF-AST-004"

// Suggestions attached to AssetRule findings.
const (
	astOutsideSuggestion = "place the file inside the project directory and refer to it by a project-relative path"
	astMissingSuggestion = "add the file to the project or correct the path"
	astAssetsSuggestion  = `move the image under the project's assets/ directory`
	astEncodedSuggestion = "write the file name as plain text, without ^^ notation"
	astCleanSuggestion   = `write the path as assets/<dir>/<file>, with "/" separators and no empty, "." or ".." segment`
)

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
	r := &assetResolver{rootPath: in.ProjectRoot}
	defer r.close()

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
			})
		}
		st, err := r.resolve(rel)
		switch {
		case st == resolveOutside:
			report("which is outside project", astOutsideSuggestion)
		case !strings.HasPrefix(rel, astAssetsPrefix):
			report("which is not under assets/, so the exporter does not copy it", astAssetsSuggestion)
		case fsutil.CheckAssetPath(rel) != nil:
			report(`which is not a clean path under assets/ (an empty, "." or ".." segment, a backslash or a NUL byte), so the exporter refuses to copy it`,
				astCleanSuggestion)
		case st == resolveMissing:
			report("which is not found", astMissingSuggestion)
		case st == resolveError:
			report(fmt.Sprintf("which cannot be checked: %v", err), astMissingSuggestion)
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
		cands := texCandidates(ref.cmd, ref.arg)
		decided := false // a candidate exists or was reported
	candidates:
		for _, c := range cands {
			st, err := r.resolve(c)
			switch st {
			case resolveFound:
				decided = true
				break candidates
			case resolveMissing:
				continue
			case resolveOutside:
				report(fmt.Sprintf("%s file %q is outside project", ref.cmd, c), astOutsideSuggestion)
			default:
				report(fmt.Sprintf("%s file %q cannot be checked: %v", ref.cmd, c, err), astMissingSuggestion)
			}
			decided = true
			break
		}
		if !decided {
			report(fmt.Sprintf("%s file %q not found (tried %s)", ref.cmd, ref.arg, quoteList(cands)), astMissingSuggestion)
		}
	}
	return out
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
	case `\includepdf`:
		return []string{arg + ".pdf", arg}
	case `\input`, `\include`:
		if !strings.HasSuffix(arg, ".tex") {
			return []string{arg + ".tex", arg}
		}
	}
	return []string{arg}
}

// texFileRef is one literal file argument of a file-reading command.
type texFileRef struct {
	cmd       string // the command, e.g. `\input`
	arg       string // the file argument, trimmed
	line, col int    // position of the command
}

// texFileRefs returns the literal file arguments of every
// `\includegraphics`, `\includepdf`, `\input`, `\include` and
// `\addbibresource` in toks, in source order. Non-literal arguments and `#`
// macro parameters are skipped.
func texFileRefs(toks []Token) []texFileRef {
	var refs []texFileRef
	for i, t := range toks {
		if t.Kind != Command {
			continue
		}
		switch t.Value {
		case `\includegraphics`, `\includepdf`, `\input`, `\include`, `\addbibresource`:
		default:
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
	i, rest := skipArgSpace(toks, i, "")
	maxOpt := 0
	switch cmd {
	case `\includegraphics`:
		maxOpt = 2
		if strings.HasPrefix(rest, "*") {
			i, rest = skipArgSpace(toks, i, rest[1:])
		}
	case `\includepdf`, `\addbibresource`:
		maxOpt = 1
	}
	for n := 0; n < maxOpt && strings.HasPrefix(rest, "["); n++ {
		i, rest, ok = skipOptional(toks, i, rest[1:])
		if !ok {
			return "", false
		}
		i, rest = skipArgSpace(toks, i, rest)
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
	if i >= len(toks) || toks[i].Kind != BeginGroup {
		return "", false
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
				return strings.TrimSpace(b.String()), true
			}
			depth--
		default:
			return "", false
		}
	}
	return "", false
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
	resolveError                        // could not be checked
)

// errNoProjectRoot is reported when Input.ProjectRoot is empty.
var errNoProjectRoot = errors.New("no project root to resolve it against")

// assetResolver resolves project-relative paths for one Check call. The
// *os.Root is opened on first use and closed by close.
type assetResolver struct {
	rootPath string
	root     *os.Root
	rootErr  error
	opened   bool
}

// resolve classifies rel. The containment check (fsutil.SafeJoin) always
// runs first; the file is then looked up through the *os.Root.
func (r *assetResolver) resolve(rel string) (resolveStatus, error) {
	if r.rootPath == "" {
		return resolveError, errNoProjectRoot
	}
	if _, err := fsutil.SafeJoin(r.rootPath, rel); err != nil {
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
		return resolveError, fmt.Errorf("project root cannot be opened: %w", r.rootErr)
	}
	info, err := r.root.Stat(filepath.Clean(filepath.FromSlash(rel)))
	if err != nil {
		if isNotFound(err) {
			return resolveMissing, nil
		}
		return resolveError, err
	}
	if !info.Mode().IsRegular() {
		return resolveMissing, nil
	}
	return resolveFound, nil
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
