package solver

import (
	"errors"
	"fmt"
	"strings"
	"text/template"
	"text/template/parse"
)

const (
	// maxRenderWork is the work one emitByEngine template may do in one render, in bytes: what it
	// writes, what its print functions build, and the size of each step it takes.
	maxRenderWork = 128 << 10
	// stepWork is the work of one turn of a range or one call of a defined template, on top of
	// the length of the source it runs.
	stepWork = 16
)

var errRenderWork = errors.New("the template does more work than a preamble option may")

// stepFunc is called at each step. It is not known while a template is parsed, so an author
// cannot name it.
const stepFunc = "luzStep"

// renderBudget is the output of one render of a plugin's or the Core's template, and the work
// left to it (LW-306): a small template can loop, or double a string, without an end in sight.
type renderBudget struct {
	left int
	out  strings.Builder
}

func (b *renderBudget) spend(n int) error {
	if n > b.left {
		b.left = 0
		return errRenderWork
	}
	b.left -= n
	return nil
}

// Write implements io.Writer.
func (b *renderBudget) Write(p []byte) (int, error) {
	if err := b.spend(len(p)); err != nil {
		return 0, err
	}
	return b.out.Write(p)
}

// execute runs t, which must not be used again: its trees are changed to count the steps.
func (b *renderBudget) execute(t *template.Template, data any) error {
	for _, d := range t.Templates() {
		if d.Tree != nil {
			n, err := countSteps(d.Root)
			if err != nil {
				return err
			}
			if err := addStep(d.Root, n); err != nil {
				return err
			}
		}
	}
	// The builtins that can build a string longer than what they are given.
	print := func(f func(...any) string) func(...any) (string, error) {
		return func(args ...any) (string, error) { return b.build(1, 0, args, func() string { return f(args...) }) }
	}
	t.Funcs(template.FuncMap{
		stepFunc:   func(n int) (string, error) { return "", b.spend(n) },
		"print":    print(fmt.Sprint),
		"println":  print(fmt.Sprintln),
		"html":     print(template.HTMLEscaper),
		"js":       print(template.JSEscaper),
		"urlquery": print(template.URLQueryEscaper),
		"printf": func(format string, args ...any) (string, error) {
			// Each verb may repeat the longest argument, as in "%[1]s%[1]s".
			return b.build(1+strings.Count(format, "%"), padding(format, args), args, func() string { return fmt.Sprintf(format, args...) })
		},
	})
	return t.Execute(b, data)
}

// build returns f(), a string made of args, each used at most times over, and of pad bytes of
// padding. It is refused before it is built when these are over the budget.
func (b *renderBudget) build(times, pad int, args []any, f func() string) (string, error) {
	if pad > b.left {
		return "", errRenderWork
	}
	n := 0
	for _, a := range args {
		if d, ok := a.(renderData); ok {
			a = d.Value
		}
		if s, ok := a.(string); ok {
			n += len(s)
		}
	}
	if n > b.left/times {
		return "", errRenderWork
	}
	s := f()
	return s, b.spend(len(s))
}

// padding returns the sum of the widths and precisions in a printf format, each of which may
// make fmt write that many bytes. A "*" counts as the largest int in args.
func padding(format string, args []any) int {
	star := 0
	for _, a := range args {
		if n, ok := a.(int); ok {
			star = max(star, n, -n)
		}
	}
	sum := 0
	add := func(n int) { sum = min(sum+min(n, maxRenderWork+1), maxRenderWork+1) }
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		n := 0
		for i++; i < len(format) && strings.IndexByte("+-# 0123456789.[]*", format[i]) >= 0; i++ {
			switch c := format[i]; {
			case c >= '0' && c <= '9':
				n = min(n*10+int(c-'0'), maxRenderWork+1)
				continue
			case c == '*':
				add(star)
			}
			add(n)
			n = 0
		}
		add(n)
	}
	return sum
}

// addStep puts a call of stepFunc at the start of l, the body of a range or of a template, for
// running n bytes of source.
func addStep(l *parse.ListNode, n int) error {
	src := fmt.Sprintf("{{%s %d}}", stepFunc, stepWork+n)
	step, err := parse.Parse("step", src, "", "", map[string]any{stepFunc: ""})
	if err != nil {
		return err
	}
	l.Nodes = append(step["step"].Root.Nodes, l.Nodes...)
	return nil
}

// countSteps calls addStep for every range in l and returns the length of the source of l,
// which bounds what running it once does, whatever it calls: a node costs at least a byte.
func countSteps(l *parse.ListNode) (int, error) {
	if l == nil {
		return 0, nil
	}
	total := 0
	for _, n := range l.Nodes {
		var b *parse.BranchNode
		switch n := n.(type) {
		case *parse.IfNode:
			b = &n.BranchNode
		case *parse.WithNode:
			b = &n.BranchNode
		case *parse.RangeNode:
			b = &n.BranchNode
		default:
			total += len(n.String())
			continue
		}
		total += len("{{if }}{{end}}") + len(b.Pipe.String())
		w, err := countSteps(b.List)
		if err != nil {
			return 0, err
		}
		orElse, err := countSteps(b.ElseList)
		if err != nil {
			return 0, err
		}
		total += w + orElse
		// After w is known: a body measured again here would double the time at each level.
		if b.NodeType == parse.NodeRange {
			if err := addStep(b.List, w); err != nil {
				return 0, err
			}
		}
	}
	return total, nil
}
