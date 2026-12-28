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
	// writes, what its print functions build, and stepWork for each step.
	maxRenderWork = 1 << 20
	// stepWork is the work of one turn of a range or one call of a defined template.
	stepWork = 64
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
	step, err := parse.Parse(t.Name(), "{{"+stepFunc+"}}", "", "", map[string]any{stepFunc: ""})
	if err != nil {
		return err
	}
	call := step[t.Name()].Root.Nodes[0]
	for _, d := range t.Templates() {
		if d.Tree != nil {
			countSteps(d.Root, call, true)
		}
	}
	// The builtins that can build a string longer than what they are given.
	print := func(f func(...any) string) func(...any) (string, error) {
		return func(args ...any) (string, error) { return b.build(1, args, func() string { return f(args...) }) }
	}
	t.Funcs(template.FuncMap{
		stepFunc:   func() (string, error) { return "", b.spend(stepWork) },
		"print":    print(fmt.Sprint),
		"println":  print(fmt.Sprintln),
		"html":     print(template.HTMLEscaper),
		"js":       print(template.JSEscaper),
		"urlquery": print(template.URLQueryEscaper),
		"printf": func(format string, args ...any) (string, error) {
			// Each verb may repeat the longest argument, as in "%[1]s%[1]s".
			return b.build(1+strings.Count(format, "%"), args, func() string { return fmt.Sprintf(format, args...) })
		},
	})
	return t.Execute(b, data)
}

// build returns f(), a string made of args, each used at most times over. It is refused before
// it is built when the arguments alone are over the budget.
func (b *renderBudget) build(times int, args []any, f func() string) (string, error) {
	n := 0
	for _, a := range args {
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

// countSteps puts call at the start of the body of every range below l, and of l itself when
// body is set.
func countSteps(l *parse.ListNode, call parse.Node, body bool) {
	if l == nil {
		return
	}
	for _, n := range l.Nodes {
		switch n := n.(type) {
		case *parse.IfNode:
			countSteps(n.List, call, false)
			countSteps(n.ElseList, call, false)
		case *parse.WithNode:
			countSteps(n.List, call, false)
			countSteps(n.ElseList, call, false)
		case *parse.RangeNode:
			countSteps(n.List, call, true)
			countSteps(n.ElseList, call, false)
		}
	}
	if body {
		l.Nodes = append([]parse.Node{call}, l.Nodes...)
	}
}
