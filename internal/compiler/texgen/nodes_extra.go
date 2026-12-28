package texgen

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

// Feature names recorded by the emitters of this file, each naming the LaTeX
// package its macros need:
//   - FeatureGraphicx: \includegraphics (bookImage);
//   - FeatureBooktabs: \toprule, \midrule, \bottomrule (table);
//   - FeatureTabularx: the tabularx environment and its X columns (table).
const (
	FeatureGraphicx = "graphicx"
	FeatureBooktabs = "booktabs"
	FeatureTabularx = "tabularx"
)

// Scene-break ornaments (references/02 §OTHER NODES). Each becomes
// \luzscenebreak{<ornament>}, defined by core.luz_macros (LW-036).
var sceneOrnaments = map[string]bool{"asterism": true, "blank": true, "line": true}

// assetsPrefix is the directory every bookImage asset lives under.
const assetsPrefix = "assets/"

// assetPathForbidden are the characters an asset path may not hold, as in
// the AST validator: a backslash, a double quote and the TeX specials that
// cannot be written literally inside the file argument of \includegraphics
// ({ } % # ~ ^ $ &). Space, '_' and non-ASCII letters are allowed and are
// written as is: LaTeX (2020 and later) reads them in file names.
const assetPathForbidden = "\\\"{}%#~^$&"

// Errors wrapped by the emitters of this file.
var (
	// ErrInvalidAssetPath: a bookImage assetPath that is not a safe relative
	// path under assets/ (see assetPathTeX).
	ErrInvalidAssetPath = errors.New("texgen: invalid asset path")
)

func init() {
	extraBlocks = map[string]blockFunc{
		ast.NodeSceneBreak:  sceneBreakTeX,
		ast.NodeBookImage:   bookImageTeX,
		ast.NodeBulletList:  listTeX,
		ast.NodeOrderedList: listTeX,
		ast.NodeTable:       tableTeX,
	}
}

// installHooks sets the inline hook that emits footnotes and annotation
// anchors. anns are the document annotations, compiled at their anchors per
// opts.AnnotationModes (annotations.go, LW-027). EmitDocument calls it; tests
// may call it on a bare Emitter.
func installHooks(e *Emitter, opts EmitOptions, anns []ast.Annotation) {
	h := &inlineHooks{e: e, opts: opts, notes: buildAnnotationIndex(anns, opts.AnnotationModes)}
	e.inlineHook = h.emit
}

// inlineHooks emits the inline nodes inline.go hands to the hook.
type inlineHooks struct {
	e          *Emitter
	opts       EmitOptions
	notes      annotationIndex
	inFootnote bool
}

func (h *inlineHooks) emit(n ast.Node) (string, FeatureSet, error) {
	switch n.Type {
	case ast.NodeFootnote:
		return h.footnote(n)
	case ast.NodeAnnotationAnchor:
		return h.notes.anchorTeX(n, h.inFootnote)
	}
	return "", nil, fmt.Errorf("%w: %s is not handled by the inline hook", ErrUnsupportedNode, n.Type)
}

// footnote renders \footnote{<inline content>}. The content is emitted like
// paragraph content (EscapeTeX, marks, links), so links inside a footnote are
// plain \href also when the footnote sits in a heading. The output is glued
// to the text before it by the inline emitter.
//
// A footnote in a heading is safe: an unstarred sectioning command gets the
// plain short title (LW-025 needsShortTitle), so the footnote never reaches
// the TOC, running heads or PDF bookmarks, and a starred command writes its
// title nowhere else. A footnote inside a footnote is rejected.
func (h *inlineHooks) footnote(n ast.Node) (string, FeatureSet, error) {
	if h.inFootnote {
		return "", nil, fmt.Errorf("%w: footnote inside a footnote", ErrUnsupportedNode)
	}
	h.inFootnote = true
	defer func() { h.inFootnote = false }()
	tex, fs, err := h.e.inlineTeX(n.Content, false)
	if err != nil {
		return "", nil, err
	}
	return `\footnote{` + tex + `}`, fs, nil
}

// sceneBreakTeX renders \luzscenebreak{<ornament>}. A missing or null
// ornament is asterism (the editor default); any other value is an error.
func sceneBreakTeX(_ *Emitter, n ast.Node, path string) (string, FeatureSet, error) {
	orn, ok, err := optString(n.Attrs, "ornament")
	if err != nil {
		return "", nil, attrErr(n, path, "ornament", "%v", err)
	}
	if !ok {
		orn = "asterism"
	}
	if !sceneOrnaments[orn] {
		return "", nil, attrErr(n, path, "ornament", "must be asterism|blank|line, got %q", orn)
	}
	return `\luzscenebreak{` + orn + `}`, FeatureSet{FeatureLuzMacros: true}, nil
}

// bookImageTeX renders a figure:
//
//	\begin{figure}[htbp]
//	\centering
//	\includegraphics[width=<p/100>\linewidth]{<assetPath>}
//	\caption{<EscapeTeX(caption)>}
//	\label{<EscapeLabel(anchorId)>}
//	\end{figure}
//
// widthPercent is a number in (0,100] (as in the AST validator), absent or
// null meaning 100; it is rounded to two decimals and 100 is written as
// width=\linewidth. The caption line is left out when caption is absent,
// null or empty. With a caption the anchor is a plain \label after it (the
// figure counter); without one it is \phantomsection\label (hyperref), so
// \ref and links still land on the figure. The asset path follows
// assetPathTeX.
func bookImageTeX(_ *Emitter, n ast.Node, path string) (string, FeatureSet, error) {
	fs := FeatureSet{FeatureGraphicx: true}
	raw, _, err := optString(n.Attrs, "assetPath")
	if err != nil {
		return "", nil, attrErr(n, path, "assetPath", "%v", err)
	}
	asset, err := assetPathTeX(raw)
	if err != nil {
		return "", nil, &BlockError{Path: path, NodeType: n.Type, Attr: "assetPath", Detail: err.Error(), Err: ErrInvalidBlockAttr}
	}

	width := `\linewidth`
	if v, present := n.Attrs["widthPercent"]; present && v != nil {
		p, ok := floatValue(v)
		if !ok || !(p > 0 && p <= 100) {
			return "", nil, attrErr(n, path, "widthPercent", "must be a number in (0,100] or null, got %v", v)
		}
		frac := math.Round(p*100) / 10000 // two decimals of the percentage
		if frac <= 0 {
			return "", nil, attrErr(n, path, "widthPercent", "rounds to 0, got %v", v)
		}
		if frac < 1 {
			width = strconv.FormatFloat(frac, 'f', -1, 64) + `\linewidth`
		}
	}

	caption, _, err := optString(n.Attrs, "caption")
	if err != nil {
		return "", nil, attrErr(n, path, "caption", "%v", err)
	}
	anchor, hasAnchor, err := optString(n.Attrs, ast.AttrAnchorID)
	if err != nil {
		return "", nil, attrErr(n, path, ast.AttrAnchorID, "%v", err)
	}
	if hasAnchor && anchor == "" {
		return "", nil, attrErr(n, path, ast.AttrAnchorID, "must not be empty")
	}

	var b strings.Builder
	b.WriteString("\\begin{figure}[htbp]\n\\centering\n")
	b.WriteString(`\includegraphics[width=` + width + `]{` + asset + "}\n")
	if caption != "" {
		b.WriteString(`\caption{` + EscapeTeX(caption) + "}\n")
	}
	if hasAnchor {
		if caption == "" {
			fs[FeatureHyperref] = true
			b.WriteString(`\phantomsection`)
		}
		b.WriteString(`\label{` + EscapeLabel(anchor) + "}\n")
	}
	b.WriteString(`\end{figure}`)
	return b.String(), fs, nil
}

// assetPathTeX checks a bookImage assetPath and returns it as written into
// \includegraphics{…}. The rule (the same as the AST validator's, applied
// again so texgen never trusts its input):
//   - valid UTF-8 with no control character;
//   - relative and under assets/: it must start with "assets/", so an
//     absolute path ("/x", "C:/x", "//host/x") can never reach TeX;
//   - '/' separators only (no backslash), and no empty, "." or ".." segment,
//     so it cannot climb out of the project's assets directory;
//   - none of the characters " { } % # ~ ^ $ &: they cannot be written in a
//     TeX file name literally (comment, parameter, active character, group).
//
// Space, '_' and non-ASCII letters pass unchanged; they are valid in LaTeX
// file names (checked with lualatex on "assets/my fig_1.png" and
// "assets/sub/ação.png"). The path is relative to the build directory, where
// the exporter links the project's assets/ (LW-049).
func assetPathTeX(p string) (string, error) {
	bad := func(format string, args ...any) (string, error) {
		return "", fmt.Errorf("%w: %s, got %q", ErrInvalidAssetPath, fmt.Sprintf(format, args...), p)
	}
	if !utf8.ValidString(p) {
		return bad("must be valid UTF-8")
	}
	for _, r := range p {
		switch {
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return bad("must not contain control characters")
		case strings.ContainsRune(assetPathForbidden, r):
			return bad(`must not contain \ " { } %% # ~ ^ $ &`)
		}
	}
	if !strings.HasPrefix(p, assetsPrefix) {
		return bad(`must be a relative path under "assets/"`)
	}
	for _, seg := range strings.Split(p[len(assetsPrefix):], "/") {
		switch seg {
		case "":
			return bad("must not contain empty segments or end with /")
		case ".", "..":
			return bad(`must not contain "." or ".." segments`)
		}
	}
	return p, nil
}

// listTeX renders a bulletList as itemize and an orderedList as enumerate:
//
//	\begin{itemize}
//	\item <first paragraph>
//
//	<further blocks of the item, nested lists included>
//	\item …
//	\end{itemize}
//
// Every block of an item goes through the block emitter, so nested lists,
// quotes and block attrs work inside items. Nesting is bounded by LaTeX, not
// checked here: at most 4 itemize and 4 enumerate levels, and 6 list levels
// in total, quote environments included ("Too deeply nested" beyond that;
// PF-STR-008 reports it before the export). An item whose content starts
// with '[' gets \item{} so the text is not read as \item's optional label.
// orderedList.start (an integer, default 1) other than 1 sets the counter of
// the current enumerate level. A list with no listItem, or a child that is
// not a listItem, is not a list this emitter handles (ErrUnsupportedBlock).
func listTeX(e *Emitter, n ast.Node, path string) (string, FeatureSet, error) {
	env := "itemize"
	if n.Type == ast.NodeOrderedList {
		env = "enumerate"
	}
	if len(n.Content) == 0 {
		return "", nil, &BlockError{Path: path, NodeType: n.Type, Detail: "list holds no listItem", Err: ErrUnsupportedBlock}
	}
	fs := FeatureSet{}
	var b strings.Builder
	b.WriteString(`\begin{` + env + "}\n")
	if n.Type == ast.NodeOrderedList {
		if v, present := n.Attrs["start"]; present && v != nil {
			start, ok := intValue(v)
			if !ok {
				return "", nil, attrErr(n, path, "start", "must be an integer, got %v", v)
			}
			if start != 1 {
				// \@enumctr names the counter of this enumerate level
				// (enumi..enumiv); the next \item steps it to start.
				b.WriteString(`\setcounter{\csname @enumctr\endcsname}{` + strconv.Itoa(start-1) + "}\n")
			}
		}
	}
	for i, item := range n.Content {
		ipath := joinPath(path, i)
		if item.Type != ast.NodeListItem {
			return "", nil, &BlockError{Path: ipath, NodeType: item.Type, Detail: "list child is not a listItem", Err: ErrUnsupportedBlock}
		}
		body, err := blocksTeX(e, item, ipath, fs, "\n\n")
		if err != nil {
			return "", nil, err
		}
		b.WriteString(`\item`)
		switch {
		case body == "":
		case strings.HasPrefix(body, "["):
			b.WriteString("{}" + body)
		default:
			b.WriteString(" " + body)
		}
		b.WriteString("\n")
	}
	b.WriteString(`\end{` + env + `}`)
	return b.String(), fs, nil
}

// tableTeX renders a table:
//
//	\noindent\begin{tabularx}{\linewidth}{X…X}
//	\toprule
//	<header rows>
//	\midrule
//	<body rows>
//	\bottomrule
//	\end{tabularx}
//
// Without \noindent the table, as wide as the line, would start at the paragraph
// indent and end in the right margin (LW-266).
//
// There is one X column per cell of the widest row; shorter rows are padded
// with empty cells. The leading rows made only of tableHeader cells are the
// header, followed by \midrule when body rows follow; a tableHeader cell in
// a later row (a row header) is an ordinary cell. Cells are emitted by
// cellTeX, each as one {…} group, so every row starts with '{': a first cell
// whose text starts with '[' or '*' can never be read as the optional
// argument of \toprule, \midrule or the \tabularnewline ending the previous row.
// Rows never end in \\: cellTeX would rewrite it in a table inside a cell, and the
// PDF would fail (LW-266). colspan and rowspan other than 1 are not supported
// (ErrInvalidBlockAttr).
func tableTeX(e *Emitter, n ast.Node, path string) (string, FeatureSet, error) {
	if len(n.Content) == 0 {
		return "", nil, &BlockError{Path: path, NodeType: n.Type, Detail: "table holds no tableRow", Err: ErrUnsupportedBlock}
	}
	fs := FeatureSet{FeatureBooktabs: true, FeatureTabularx: true}
	cols := 0
	rows := make([][]string, len(n.Content))
	headerRows := 0
	inHeader := true
	for i, row := range n.Content {
		rpath := joinPath(path, i)
		if row.Type != ast.NodeTableRow {
			return "", nil, &BlockError{Path: rpath, NodeType: row.Type, Detail: "table child is not a tableRow", Err: ErrUnsupportedBlock}
		}
		if len(row.Content) == 0 {
			return "", nil, &BlockError{Path: rpath, NodeType: row.Type, Detail: "tableRow holds no cell", Err: ErrUnsupportedBlock}
		}
		allHeader := true
		for j, cell := range row.Content {
			cpath := joinPath(rpath, j)
			if cell.Type != ast.NodeTableCell && cell.Type != ast.NodeTableHeader {
				return "", nil, &BlockError{Path: cpath, NodeType: cell.Type, Detail: "row child is not a tableCell or tableHeader", Err: ErrUnsupportedBlock}
			}
			if cell.Type != ast.NodeTableHeader {
				allHeader = false
			}
			tex, err := cellTeX(e, cell, cpath, fs)
			if err != nil {
				return "", nil, err
			}
			rows[i] = append(rows[i], tex)
		}
		cols = max(cols, len(row.Content))
		if inHeader && allHeader {
			headerRows++
		} else {
			inHeader = false
		}
	}

	var b strings.Builder
	b.WriteString(`\noindent\begin{tabularx}{\linewidth}{` + strings.Repeat("X", cols) + "}\n")
	b.WriteString("\\toprule\n")
	for i, cells := range rows {
		if i == headerRows && headerRows > 0 {
			b.WriteString("\\midrule\n")
		}
		for len(cells) < cols {
			cells = append(cells, "{}")
		}
		b.WriteString(strings.Join(cells, " & ") + ` \tabularnewline` + "\n")
	}
	b.WriteString("\\bottomrule\n")
	b.WriteString(`\end{tabularx}`)
	return b.String(), fs, nil
}

// cellTeX renders the blocks of a tableCell or tableHeader. Paragraphs keep
// their inline content (EscapeTeX turns a literal & or \ into \& and
// \textbackslash{}, so author text can never end a cell or a row); several
// blocks are separated by \par. A hard break becomes \newline{} instead of \\,
// which would end the table row. A bookImage (a float) cannot sit in a cell
// and is rejected.
//
// The cell content is wrapped in a {…} group (an empty cell is {}). tabularx
// reads its whole body as a macro argument, so a raw & in an \href URL (which
// EscapeURL keeps literal) would otherwise already be an alignment tab when
// \href splits its URL; inside the group it stays part of the URL. The group
// also guards the row start (see tableTeX).
func cellTeX(e *Emitter, cell ast.Node, path string, fs FeatureSet) (string, error) {
	for _, key := range []string{"colspan", "rowspan"} {
		if v, present := cell.Attrs[key]; present && v != nil {
			if span, ok := intValue(v); !ok || span != 1 {
				return "", &BlockError{Path: path, NodeType: cell.Type, Attr: key, Detail: fmt.Sprintf("only 1 is supported, got %v", v), Err: ErrInvalidBlockAttr}
			}
		}
	}
	if err := rejectFloats(cell, path); err != nil {
		return "", err
	}
	tex, err := blocksTeX(e, cell, path, fs, `\par `)
	if err != nil {
		return "", err
	}
	// Every \\ in emitted TeX is a line break: EscapeTeX writes a literal
	// backslash as \textbackslash{} and EscapeURL never writes one before
	// another, so this rewrite cannot touch author text.
	return "{" + strings.ReplaceAll(tex, `\\`, `\newline{}`) + "}", nil
}

// rejectFloats fails when a bookImage sits anywhere below n.
func rejectFloats(n ast.Node, path string) error {
	for i, c := range n.Content {
		p := joinPath(path, i)
		if c.Type == ast.NodeBookImage {
			return &BlockError{Path: p, NodeType: c.Type, Detail: "a figure cannot be placed inside a table cell", Err: ErrUnsupportedBlock}
		}
		if err := rejectFloats(c, p); err != nil {
			return err
		}
	}
	return nil
}

// blocksTeX renders the block children of n (a listItem or a table cell)
// joined by sep, skipping blocks that emit nothing.
func blocksTeX(e *Emitter, n ast.Node, path string, fs FeatureSet, sep string) (string, error) {
	parts := make([]string, 0, len(n.Content))
	for i, c := range n.Content {
		tex, err := e.blockTeX(c, joinPath(path, i), fs)
		if err != nil {
			return "", err
		}
		if tex != "" {
			parts = append(parts, tex)
		}
	}
	return strings.Join(parts, sep), nil
}

// attrErr is an ErrInvalidBlockAttr for attr key of n, which sits at path.
func attrErr(n ast.Node, path, key, format string, args ...any) error {
	return &BlockError{Path: path, NodeType: n.Type, Attr: key, Detail: fmt.Sprintf(format, args...), Err: ErrInvalidBlockAttr}
}

// floatValue accepts the number forms a decoded attr may take.
func floatValue(v any) (float64, bool) {
	switch t := v.(type) {
	case int:
		return float64(t), true
	case float64:
		return t, !math.IsNaN(t) && !math.IsInf(t, 0)
	case interface{ Float64() (float64, error) }: // json.Number
		f, err := t.Float64()
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}
