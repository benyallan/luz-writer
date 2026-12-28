package preflight

import "strings"

// The PF-DOC-006 warnings (LW-118, D-20 to D-22): TeX constructs that no
// lexer or allowlist can follow, so the errors of rule_doc006.go cannot see
// what they run. They are defence in depth and never block an export; the
// sandboxed TeX run is the security boundary.

const (
	suggestCatcode  = "Remove it if you can: after a category code change these checks no longer read the preamble as TeX does."
	suggestIndirect = "Write the command itself, so that these checks can see it."
	suggestExpand   = "Write the literal value if you can: these checks do not expand macros."
	suggestReread   = "Keep written text literal: TeX can read the file back and run the commands in it."
	suggestOptions  = "Use literal names, options and dates: ASCII letters, digits, spaces and ./-_+,= only."
)

// ioNames are the commands that read, write or run files. An alias of one,
// or a macro that uses one, hides it from the error checks.
var ioNames = map[string]bool{
	`\write`: true, `\immediate`: true, `\openout`: true, `\openin`: true,
	`\input`: true, `\@@input`: true, `\@input`: true, `\@iinput`: true,
}

// expansionCommands are the primitives that compute a value or decide by
// expansion what TeX reads next.
var expansionCommands = map[string]bool{
	`\romannumeral`: true, `\number`: true, `\the`: true, `\numexpr`: true,
	`\unexpanded`: true, `\detokenize`: true, `\chardef`: true,
	`\if`: true, `\ifx`: true, `\ifcat`: true, `\ifnum`: true, `\ifdim`: true, `\ifodd`: true,
	`\ifvmode`: true, `\ifhmode`: true, `\ifmmode`: true, `\ifinner`: true, `\ifvoid`: true,
	`\ifhbox`: true, `\ifvbox`: true, `\ifeof`: true, `\iftrue`: true, `\iffalse`: true, `\ifcase`: true,
	`\ifdefined`: true, `\ifcsname`: true, `\iffontchar`: true, `\ifincsname`: true,
	`\ifabsnum`: true, `\ifabsdim`: true, `\ifpdfabsnum`: true, `\ifpdfabsdim`: true,
	`\ifprimitive`: true, `\ifpdfprimitive`: true, `\ifcondition`: true,
}

// expl3Writers are the expl3 functions that open or write a file, and
// expl3Catcodes the ones that change category codes or read text again
// under new ones, as prefixes of their names without leading `_`.
var (
	expl3Writers = []string{
		"iow_open:", "iow_open_stream:", "kernel_iow_open:", "iow_now:", "iow_shipout:", "iow_shipout_e:", "iow_shipout_x:",
	}
	expl3Catcodes = []string{"char_set_catcode", "tl_rescan", "tl_set_rescan", "tl_gset_rescan", "cctab_"}
	expl3Stores   = []string{
		"tl_set", "tl_gset", "tl_const", "tl_put", "tl_gput",
		"seq_put", "seq_gput", "clist_set", "clist_gset", "clist_const", "clist_put", "clist_gput", "prop_put", "prop_gput",
	}
)

// hookCommands keep the code in one of their arguments to run it later:
// the kernel and etoolbox hooks and the token parameters of TeX. The value is
// the number of arguments, of which the last is the code.
var hookCommands = map[string]int{
	`\AtBeginDocument`: 1, `\AtEndDocument`: 1, `\AtBeginDvi`: 1, `\AtEndDvi`: 1,
	`\AtEndOfPackage`: 1, `\AtEndOfClass`: 1, `\AddToHook`: 2, `\AddToHookNext`: 2,
	`\AtEndPreamble`: 1, `\AfterEndPreamble`: 1, `\AfterEndDocument`: 1,
	`\AtBeginEnvironment`: 2, `\AtEndEnvironment`: 2, `\BeforeBeginEnvironment`: 2, `\AfterEndEnvironment`: 2,
	`\everypar`: 1, `\everymath`: 1, `\everydisplay`: 1, `\everyhbox`: 1, `\everyvbox`: 1,
	`\everyjob`: 1, `\everycr`: 1, `\everyeof`: 1, `\output`: 1,
}

// docWarnings holds, for each unit, the index of the next command (at or
// after it) of three kinds, or len(us). They answer "does this group hold
// one?" in constant time, so nested groups stay linear.
type docWarnings struct {
	*docAnalysis
	cmd    []int // any control sequence
	io     []int // one of ioNames
	stored []int // one of ioNames, or a dangerous name (groupOf)
	// dangling: a stored one that the end of its group cuts off from its
	// arguments, as in `{\let}`.
	dangling []int
	// lower and upper report whether the source has `\lowercase` and
	// `\uppercase`.
	lower, upper bool
}

// warn adds the warnings to the errors that check found: at most one per
// command, and none where an error already stands.
func (a *docAnalysis) warn() {
	n := len(a.us)
	w := docWarnings{docAnalysis: a, cmd: make([]int, n+1), io: make([]int, n+1), stored: make([]int, n+1), dangling: make([]int, n+1)}
	w.cmd[n], w.io[n], w.stored[n], w.dangling[n] = n, n, n, n
	ends := []int{n} // the `}` of each group open at i, innermost last
	for i := n - 1; i >= 0; i-- {
		w.cmd[i], w.io[i], w.stored[i], w.dangling[i] = w.cmd[i+1], w.io[i+1], w.stored[i+1], w.dangling[i+1]
		switch a.us[i].kind {
		case uEnd:
			ends = append(ends, i)
			continue
		case uBegin:
			if len(ends) > 1 {
				ends = ends[:len(ends)-1]
			}
			continue
		case uChar:
			continue
		}
		w.lower = w.lower || a.us[i].cmd == `\lowercase`
		w.upper = w.upper || a.us[i].cmd == `\uppercase`
		w.cmd[i] = i
		names, _ := a.readings(i)
		for _, name := range names {
			if ioNames[name] {
				w.io[i], w.stored[i] = i, i
			}
		}
		if _, g := dangerousIn(names); g != groupNone {
			w.stored[i] = i
		}
		if w.stored[i] == i && w.isDangling(i, names, ends[len(ends)-1]) {
			w.dangling[i] = i
		}
	}
	a.warning = true
	a.errorAt = make(map[[2]int]bool, len(a.found))
	for _, f := range a.found {
		a.errorAt[[2]int{f.line, f.col}] = true
	}
	for i := range a.us {
		if a.us[i].kind == uCmd {
			w.command(i)
		}
	}
}

// command reports the first warning that applies to the command at unit i.
func (w docWarnings) command(i int) {
	u := w.us[i]
	name, next := w.commandName(i)
	expl, _ := w.expl3Name(i)
	explNext := w.explNext(i, expl)
	expl = strings.TrimLeft(expl, "_")
	shown := "`\\" + strings.TrimPrefix(name, `\`) + "`"
	if strings.Contains(expl, ":") {
		shown = "`\\" + expl + "`"
	}
	switch {
	case name == `\catcode` || name == `\catcodetable` || hasAnyPrefix(expl, expl3Catcodes):
		w.report(u, shown+" changes how TeX reads the characters after it, which can hide a command from these checks", suggestCatcode)
	case (name == `\lccode` && w.lower) || (name == `\uccode` && w.upper):
		w.report(u, shown+" changes the characters that `\\lowercase` or `\\uppercase` makes, which can hide a command or a `|` from these checks", suggestCatcode)
	case name == `\scantokens` || name == `\scantextokens`:
		w.report(u, shown+" reads its text again as TeX source, which can build a command these checks do not see", suggestIndirect)
	case name == `\csname` || name == `\begincsname` || nameWrappers[name] || csArgs[name] != "" ||
		expl == "use:c" || expl == "cs:w" || (name == `\ExpandArgs` && w.expandsName(next)):
		w.report(u, shown+" builds a command from its name, which can hide a command from these checks", suggestIndirect)
	case expansionCommands[name]:
		if !w.covered[i] { // an error already rejects the argument it is in
			w.report(u, shown+" computes a value that these checks do not follow", suggestExpand)
		}
	case w.aliasesIO(i, next, name, explNext, expl):
		w.report(u, shown+" copies, redefines or wraps a command that reads or writes files: the checks follow only its literal use", suggestIndirect)
	case name == `\write` && w.writesCommand(next):
		w.reportAt(i, "`\\write` writes a control sequence to a file that TeX can read back and run", suggestReread)
	case hasAnyPrefix(expl, expl3Writers):
		w.report(u, shown+" opens or writes a file that TeX can read back and run", suggestReread)
	case isExplInput(expl):
		w.report(u, shown+" reads a file that the `\\input` checks do not follow", suggestFile)
	case (name == `\PassOptionsToPackage` || name == `\PassOptionsToClass`) && !w.literalGroups(next, 2):
		w.report(u, shown+" passes options or names a package in a form that is not literal", suggestOptions)
	case packageCommands[name] && !w.literalDate(next):
		w.report(u, shown+" has a date argument that is not literal", suggestOptions)
	case w.storesCommand(name, next, explNext, expl):
		w.report(u, shown+" stores a command to run later, where the checks do not see it", suggestIndirect)
	case hookCommands[name] > 0 && w.hooksDangling(next, hookCommands[name]):
		w.report(u, shown+" ends its code with a command that takes its arguments from the text after it", suggestIndirect)
	case w.buildsCArg(explNext, expl):
		w.report(u, shown+" builds a command from a name that is not literal", suggestIndirect)
	}
}

// groupEnd returns the index of the `}` of the group at unit i, or the end
// of the source when the group is unclosed.
func (w docWarnings) groupEnd(i int) int {
	if m := w.match[i]; m >= 0 {
		return m
	}
	return len(w.us)
}

// isGroup reports whether a group starts at unit i.
func (w docWarnings) isGroup(i int) bool { return i < len(w.us) && w.us[i].kind == uBegin }

// holds reports whether the argument at unit i, a group or one control
// sequence, has a command of the kind that next indexes.
func (w docWarnings) holds(next []int, i int) bool {
	if w.isGroup(i) {
		return next[i] < w.groupEnd(i)
	}
	return i < len(w.us) && next[i] == i
}

// skipArg returns the index after the argument at unit i.
func (w docWarnings) skipArg(i int) int {
	switch {
	case w.isGroup(i):
		return min(w.groupEnd(i)+1, len(w.us))
	case w.us[i].kind == uCmd:
		_, next := w.readings(i)
		return next
	}
	return i + 1
}

// aliasesIO reports whether the alias or definition command at unit i has
// one of ioNames among its arguments or in its body.
func (w docWarnings) aliasesIO(i, next int, name string, explNext int, expl string) bool {
	spec, ok := aliasCommands[name]
	if !ok {
		if spec, ok = explAliasSpec(expl); !ok {
			return false
		}
		next = explNext
	}
	j := next
	for range spec.args {
		if j = w.skipArgSep(j); j >= len(w.us) || w.us[j].kind == uEnd {
			return false
		}
		if w.holds(w.io, j) {
			return true
		}
		j = w.skipArg(j)
	}
	if !spec.def {
		return false
	}
	body, found := w.bodyStart(j, len(w.us), spec.specs)
	return found && w.holds(w.io, body)
}

// writesCommand reports whether the text of a `\write` with a literal
// stream, whose stream starts at unit i, has a control sequence.
func (w docWarnings) writesCommand(i int) bool {
	j, ok := w.literalStream(i)
	j = w.skipSpace(j)
	return ok && w.isGroup(j) && w.holds(w.cmd, j)
}

// isLiteralOption reports whether u may appear in a literal option list.
func isLiteralOption(u docUnit) bool {
	return u.kind == uBegin || u.kind == uEnd ||
		(u.kind == uChar && (isPackageChar(u.r) || strings.ContainsRune("!:;'()%", u.r)))
}

// literalGroups reports whether the count arguments from unit i are groups
// of literal text. No argument at all, as in `\let\x\PassOptionsToClass`
// at the end of a group, is not a use of the command.
func (w docWarnings) literalGroups(i, count int) bool {
	for range count {
		i = w.skipBlank(i)
		if i >= len(w.us) || w.us[i].kind == uEnd {
			return true
		}
		if !w.isGroup(i) {
			return false
		}
		end := w.groupEnd(i)
		for ; i < end; i++ {
			if !isLiteralOption(w.us[i]) {
				return false
			}
		}
		i++
	}
	return true
}

// literalDate reports whether the optional `[date]` after the names of a
// package command, whose arguments start at unit i, is absent or literal.
func (w docWarnings) literalDate(i int) bool {
	j := w.skipSpace(i)
	if j < len(w.us) && isChar(w.us[j], '[') {
		var ok bool
		if j, ok = w.optionArg(j + 1); !ok {
			return true // an error already
		}
		j = w.skipSpace(j)
	}
	if !w.isGroup(j) {
		return true
	}
	if j = w.skipBlank(w.groupEnd(j) + 1); j >= len(w.us) || !isChar(w.us[j], '[') {
		return true
	}
	_, ok := w.optionArg(j + 1)
	return ok
}

// skipBlank skips spaces and at most continuationLimit `%` comments.
func (w docWarnings) skipBlank(i int) int {
	i = w.skipSpace(i)
	for k := 0; k < continuationLimit && i < len(w.us) && isChar(w.us[i], '%'); k++ {
		i = w.skipSpace(w.nextLine[i])
	}
	return i
}

// storesCommand reports whether a token register (`\toks0{\let}`),
// `\aftergroup`, `\afterassignment` or an expl3 token list keeps one of
// ioNames or a dangerous name to run later.
func (w docWarnings) storesCommand(name string, next, explNext int, expl string) bool {
	switch {
	case name == `\aftergroup` || name == `\afterassignment`:
		j := w.skipSpace(next)
		return !w.isGroup(j) && w.holds(w.stored, j)
	case name == `\toks`:
		j := w.skipSpace(next)
		if j < len(w.us) && w.us[j].kind == uCmd {
			j = w.skipArg(j) // a register number held in a command
		}
		for j < len(w.us) && (isSpaceUnit(w.us[j]) || isChar(w.us[j], '=') ||
			(w.us[j].kind == uCmd && w.us[j].cmd == `\expandafter`) || (w.us[j].kind == uChar && '0' <= w.us[j].r && w.us[j].r <= '9')) {
			j++
		}
		return w.isGroup(j) && w.holds(w.stored, j)
	case strings.Contains(expl, ":") && hasAnyPrefix(expl, expl3Stores):
		_, sig, _ := strings.Cut(expl, ":")
		j := w.skipSpace(explNext)
		for n := range sig { // the first argument is the variable
			if j >= len(w.us) || w.us[j].kind == uEnd {
				return false
			}
			if n > 0 && w.holds(w.stored, j) {
				return true
			}
			j = w.skipSpace(w.skipArg(j))
		}
	}
	return false
}

// isDangling reports whether the command at unit i, one of ioNames or a
// dangerous name with the given readings, has nothing after it before unit
// end, or is an aliasing command without all its arguments there.
func (w docWarnings) isDangling(i int, names []string, end int) bool {
	_, next := w.readings(i)
	if j := w.skipArgSep(next); j >= end {
		return true
	}
	_, g := dangerousIn(names)
	return g == groupAlias && !w.argsComplete(names, next, end)
}

// hooksDangling reports whether the last of the count arguments of a
// hookCommands command, which start at unit i, holds a dangling command.
func (w docWarnings) hooksDangling(i, count int) bool {
	for n := range count { // `\AddToHook{hook}[label]{code}`
		i = w.skipArgSep(i)
		for i < len(w.us) && w.us[i].kind == uCmd && w.us[i].cmd == `\expandafter` {
			i = w.skipArgSep(i + 1)
		}
		if i < len(w.us) && isChar(w.us[i], '[') {
			for k := 0; i < len(w.us) && k < maxNameLen*4 && !isChar(w.us[i], ']'); k++ {
				i++
			}
			i = w.skipArgSep(i + 1)
		}
		if !w.isGroup(i) {
			return false
		}
		if n == count-1 && w.holds(w.dangling, i) {
			return true
		}
		i = w.skipArg(i)
	}
	return false
}

// expandsName reports whether the types of an `\ExpandArgs` at unit i ask
// for a name (`c`), or are not literal.
func (w docWarnings) expandsName(i int) bool {
	sig, args := w.expandArgs(i)
	return args >= len(w.us) || strings.Contains(sig, "c")
}

// buildsCArg reports whether a `c` argument of the expl3 function expl,
// whose arguments start at unit i, has a control sequence in its name.
func (w docWarnings) buildsCArg(i int, expl string) bool {
	_, sig, _ := strings.Cut(expl, ":")
	for _, s := range sig {
		if i = w.skipSpace(i); i >= len(w.us) || w.us[i].kind == uEnd || !strings.ContainsRune("NncVvoxefTF", s) {
			return false
		}
		if s == 'c' && w.holds(w.cmd, i) {
			return true
		}
		i = w.skipArg(i)
	}
	return false
}
