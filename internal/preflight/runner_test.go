package preflight

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// Ids of the testdata/runner/book fixture.
const (
	runNodeOne   = "01JD000000000000000000000B"
	runNodeTwo   = "01JD000000000000000000000C"
	runNodeExtra = "01JD000000000000000000000E"
	runNodeEmpty = "01JD000000000000000000000D"

	runCompAll      = "01JD0000000000000000000010" // merged, every node
	runCompSplit    = "01JD0000000000000000000011" // split: one, two
	runCompPartSplt = "01JD0000000000000000000012" // split: part (one, two), empty group
	runCompOnlyOne  = "01JD0000000000000000000013" // merged: one
	runCompEmpty    = "01JD0000000000000000000014" // merged: the empty group
)

// openRunFixture copies the fixture project to a temp dir, applies edit to
// that copy and opens it.
func openRunFixture(t *testing.T, edit func(dir string)) (*workspace.Service, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "book")
	if err := os.CopyFS(dir, os.DirFS(filepath.Join("testdata", "runner", "book"))); err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(dir)
	}
	s := workspace.NewService(nil, nil)
	if _, err := s.Open(dir); err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// runProfile returns a pdf profile of the fixture.
func runProfile(src domain.PreambleSourceKind, compID, engine, custom string) domain.ExportProfile {
	p := domain.NewDefaultPDFProfile("01JD0000000000000000000020", "Print", "print", compID)
	p.PreambleSource = src
	p.EngineID = engine
	p.CustomPreamblePath = custom
	return p
}

// render formats diagnostics as file|line:col|severity|code|message.
func render(d []PreFlightDiagnostic) []string {
	out := make([]string, len(d))
	for i, x := range d {
		out[i] = strings.Join([]string{x.FilePath, strconv.Itoa(x.Line) + ":" + strconv.Itoa(x.Column), string(x.Severity), x.RuleCode, x.Message}, "|")
	}
	return out
}

func mustRun(t *testing.T, r *Runner, p domain.ExportProfile) Report {
	t.Helper()
	rep, err := r.Run(context.Background(), p)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if rep.Diagnostics == nil {
		t.Fatal("Diagnostics is nil, want a non-nil slice")
	}
	if rep.ProfileID != p.ID {
		t.Errorf("ProfileID = %q, want %q", rep.ProfileID, p.ID)
	}
	return rep
}

func wantDiags(t *testing.T, got Report, want ...string) {
	t.Helper()
	if want == nil {
		want = []string{}
	}
	if g := render(got.Diagnostics); !reflect.DeepEqual(g, want) {
		t.Errorf("diagnostics:\n got  %q\n want %q", g, want)
	}
}

// --- fake rules ---

// fakeCall is one recorded Rule.Check call.
type fakeCall struct {
	code, file string
	source     bool
	docs       []string // node ids of in.Docs
	scope      []string
}

type fakeRecorder struct {
	mu    sync.Mutex
	calls []fakeCall
}

func (r *fakeRecorder) codes() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, c := range r.calls {
		if !slices.Contains(out, c.code) {
			out = append(out, c.code)
		}
	}
	slices.Sort(out)
	return out
}

func (r *fakeRecorder) byCode(code string) []fakeCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []fakeCall
	for _, c := range r.calls {
		if c.code == code {
			out = append(out, c)
		}
	}
	return out
}

// fakeRule records its calls and returns diags.
type fakeRule struct {
	code  string
	rec   *fakeRecorder
	diags []PreFlightDiagnostic
}

func (f fakeRule) Code() string { return f.code }

func (f fakeRule) Check(in Input) []PreFlightDiagnostic {
	c := fakeCall{code: f.code, file: in.FilePath, source: in.Source != "", scope: in.ScopeNodeIDs}
	for _, d := range in.Docs {
		c.docs = append(c.docs, d.NodeID)
	}
	f.rec.mu.Lock()
	f.rec.calls = append(f.rec.calls, c)
	f.rec.mu.Unlock()
	return f.diags
}

// fakeRules replaces every rule slot with a recording fake; sev, when set,
// makes each fake return one diagnostic of that severity.
func fakeRules(rec *fakeRecorder, sev DiagnosticSeverity) ruleSet {
	mk := func(code string) Rule {
		f := fakeRule{code: code, rec: rec}
		if sev != "" {
			f.diags = []PreFlightDiagnostic{{RuleCode: code, Severity: sev, FilePath: "f", Message: code}}
		}
		return f
	}
	return ruleSet{
		source:    []Rule{mk(engRuleCode), mk(ordRuleCode), mk(synRuleCode), mk(docRuleCode)},
		assets:    mk(astRuleCode),
		refs:      mk(refRuleCode),
		links:     mk(lnkRuleCode),
		structure: mk(strRuleCode),
		generated: []Rule{mk(engRuleCode), mk(ordRuleCode), mk(synRuleCode)},
	}
}

func TestRunner_RuleSelection_ByPreambleSource(t *testing.T) {
	t.Parallel()
	all := []string{astRuleCode, docRuleCode, engRuleCode, lnkRuleCode, ordRuleCode, refRuleCode, strRuleCode, synRuleCode}
	cases := []struct {
		src  domain.PreambleSourceKind
		want []string
	}{
		{domain.PreambleSourceCustomFile, all},
		{domain.PreambleSourceSolver, []string{astRuleCode, lnkRuleCode, refRuleCode, strRuleCode}},
		{domain.PreambleSourcePluginPreset, []string{astRuleCode, lnkRuleCode, refRuleCode, strRuleCode}},
	}
	for _, tc := range cases {
		t.Run(string(tc.src), func(t *testing.T) {
			t.Parallel()
			s, _ := openRunFixture(t, nil)
			rec := &fakeRecorder{}
			r := NewRunner(s, nil)
			r.rules = fakeRules(rec, "")
			mustRun(t, r, runProfile(tc.src, runCompAll, "lualatex", "preambles/clean.tex"))
			if got := rec.codes(); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("rules run = %v, want %v", got, tc.want)
			}
			// Source rules see the custom file; AST/REF see it too, with the
			// composition.
			for _, c := range rec.calls {
				custom := tc.src == domain.PreambleSourceCustomFile
				if c.source != custom || (custom && c.file != "preambles/clean.tex") {
					t.Errorf("%s: file %q source %v, want custom preamble only for custom_file", c.code, c.file, c.source)
				}
			}
			ast := rec.byCode(astRuleCode)
			if len(ast) != 1 || !reflect.DeepEqual(ast[0].docs, []string{runNodeOne, runNodeTwo, runNodeExtra}) {
				t.Errorf("PF-AST-004 calls = %+v, want one call on the composition's 3 documents", ast)
			}
		})
	}
}

func TestRunner_Ref005_OncePerUnitWithAllDocs(t *testing.T) {
	t.Parallel()
	allDocs := []string{runNodeOne, runNodeTwo, runNodeExtra}
	cases := []struct {
		name, comp string
		scopes     [][]string
	}{
		{"merged all", runCompAll, [][]string{{runNodeOne, runNodeTwo, runNodeExtra}}},
		{"merged explicit", runCompOnlyOne, [][]string{{runNodeOne}}},
		{"split", runCompSplit, [][]string{{runNodeOne}, {runNodeTwo}}},
		{"split skips empty unit", runCompPartSplt, [][]string{{runNodeOne, runNodeTwo}}},
		{"merged empty", runCompEmpty, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := openRunFixture(t, nil)
			rec := &fakeRecorder{}
			r := NewRunner(s, nil)
			r.rules = fakeRules(rec, "")
			mustRun(t, r, runProfile(domain.PreambleSourceSolver, tc.comp, "lualatex", ""))
			var scopes [][]string
			for _, c := range rec.byCode(refRuleCode) {
				if !reflect.DeepEqual(c.docs, allDocs) {
					t.Errorf("PF-REF-005 docs = %v, want every content doc %v", c.docs, allDocs)
				}
				scopes = append(scopes, c.scope)
			}
			if !reflect.DeepEqual(scopes, tc.scopes) {
				t.Errorf("PF-REF-005 scopes = %v, want %v", scopes, tc.scopes)
			}
		})
	}
}

func TestRunner_Blocked_BySeverity(t *testing.T) {
	t.Parallel()
	cases := []struct {
		sev     DiagnosticSeverity
		blocked bool
	}{
		{"", false},
		{SeverityHint, false},
		{SeverityWarning, false},
		{SeverityError, true},
	}
	for _, tc := range cases {
		t.Run("severity "+string(tc.sev), func(t *testing.T) {
			t.Parallel()
			s, _ := openRunFixture(t, nil)
			r := NewRunner(s, nil)
			r.rules = fakeRules(&fakeRecorder{}, tc.sev)
			rep := mustRun(t, r, runProfile(domain.PreambleSourceCustomFile, runCompAll, "lualatex", "preambles/clean.tex"))
			if rep.Blocked != tc.blocked {
				t.Errorf("Blocked = %v, want %v (diags %v)", rep.Blocked, tc.blocked, render(rep.Diagnostics))
			}
		})
	}
}

func TestRunner_RealRules_CleanProjectIsNotBlocked(t *testing.T) {
	t.Parallel()
	s, _ := openRunFixture(t, nil)
	r := NewRunner(s, nil)
	for _, src := range []domain.PreambleSourceKind{domain.PreambleSourceSolver, domain.PreambleSourcePluginPreset, domain.PreambleSourceCustomFile} {
		for _, engine := range []string{"lualatex", "xelatex", "pdflatex"} {
			rep := mustRun(t, r, runProfile(src, runCompAll, engine, "preambles/clean.tex"))
			wantDiags(t, rep)
			if rep.Blocked {
				t.Errorf("%s/%s: Blocked = true on a clean project", src, engine)
			}
			b, err := json.Marshal(rep)
			if err != nil {
				t.Fatal(err)
			}
			if want := `{"profileId":"01JD0000000000000000000020","diagnostics":[],"blocked":false}`; string(b) != want {
				t.Errorf("JSON = %s, want %s", b, want)
			}
		}
	}
}

func TestRunner_CustomPreamble_RealRules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, engine, tex string
		blocked           bool
		want              []string
	}{
		{"fontspec on pdflatex", "pdflatex", "\\usepackage{fontspec}\n", true, []string{
			"preambles/custom.tex|1:1|error|PF-ENG-001|",
		}},
		{"hyperref before geometry warns only", "lualatex", "\\usepackage{hyperref}\n\\usepackage{geometry}\n", false, []string{
			"preambles/custom.tex|2:1|warning|PF-ORD-002|",
		}},
		{"unbalanced brace", "lualatex", "\\newcommand{\\x}{a\n", true, []string{
			"preambles/custom.tex|",
		}},
		{"documentclass", "lualatex", "\\documentclass{book}\n", true, []string{
			"preambles/custom.tex|1:1|error|PF-DOC-006|",
		}},
		{"missing include", "lualatex", "\\input{chapters/nope}\n", true, []string{
			"preambles/custom.tex|1:1|error|PF-AST-004|",
		}},
		{"label missing target", "lualatex", "\\AtBeginDocument{\\ref{nowhere}}\n", true, []string{
			"preambles/custom.tex|1:18|error|PF-REF-005|",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := openRunFixture(t, func(dir string) {
				writeFile(t, filepath.Join(dir, "preambles", "custom.tex"), tc.tex)
			})
			rep := mustRun(t, NewRunner(s, nil), runProfile(domain.PreambleSourceCustomFile, runCompAll, tc.engine, "preambles/custom.tex"))
			if rep.Blocked != tc.blocked {
				t.Errorf("Blocked = %v, want %v", rep.Blocked, tc.blocked)
			}
			got := render(rep.Diagnostics)
			if len(got) == 0 {
				t.Fatalf("no diagnostics, want prefix %q", tc.want)
			}
			for i, w := range tc.want {
				if i >= len(got) || !strings.HasPrefix(got[i], w) {
					t.Errorf("diagnostics %q, want [%d] prefixed %q", got, i, w)
				}
			}
		})
	}
}

func TestRunner_CustomPreamble_UnusableFileIsAnErrorDiagnostic(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, path string
		edit       func(t *testing.T, dir string)
		want       string
	}{
		{"missing", "preambles/missing.tex", nil,
			`preambles/missing.tex|0:0|error|PF-AST-004|custom preamble "preambles/missing.tex" not found`},
		{"empty path", "", nil,
			"project.luz.json|0:0|error|PF-AST-004|the profile uses a custom_file preamble but customPreamblePath is empty"},
		{"traversal", "../outside.tex", nil,
			`../outside.tex|0:0|error|PF-AST-004|custom preamble "../outside.tex" is outside project`},
		{"absolute", "/etc/passwd", nil,
			`/etc/passwd|0:0|error|PF-AST-004|custom preamble "/etc/passwd" is outside project`},
		{"reserved name", "preambles/com1.tex", nil,
			`preambles/com1.tex|0:0|error|PF-AST-004|custom preamble "preambles/com1.tex" uses the reserved device name "com1", so it does not work on Windows`},
		{"directory", "preambles", nil,
			`preambles|0:0|error|PF-AST-004|custom preamble "preambles" is not a regular file`},
		{"symlink out of project", "preambles/link.tex", func(t *testing.T, dir string) {
			out := filepath.Join(t.TempDir(), "secret.tex")
			writeFile(t, out, "\\usepackage{geometry}\n")
			if err := os.Symlink(out, filepath.Join(dir, "preambles", "link.tex")); err != nil {
				t.Skipf("symlink: %v", err)
			}
		}, `preambles/link.tex|0:0|error|PF-AST-004|custom preamble "preambles/link.tex" is outside project`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := openRunFixture(t, func(dir string) {
				if tc.edit != nil {
					tc.edit(t, dir)
				}
			})
			rec := &fakeRecorder{}
			r := NewRunner(s, nil, WithTexAssembler(func(context.Context, domain.ExportProfile, []workspace.ResolvedUnit) (GeneratedFile, []GeneratedFile, error) {
				t.Error("assembler called although the custom preamble is unusable")
				return GeneratedFile{}, nil, nil
			}))
			rs := fakeRules(rec, "")
			rs.assets, rs.refs = AssetRule{}, ReferenceRule{}
			r.rules = rs
			rep := mustRun(t, r, runProfile(domain.PreambleSourceCustomFile, runCompAll, "lualatex", tc.path))
			wantDiags(t, rep, tc.want)
			if !rep.Blocked {
				t.Error("Blocked = false, want true")
			}
			if len(rec.byCode(engRuleCode)) != 0 || len(rec.byCode(synRuleCode)) != 0 {
				t.Error("TeX-only rules ran without a preamble to check")
			}
		})
	}
}

func TestRunner_Composition_RealRules(t *testing.T) {
	t.Parallel()
	nodeOne := "nodes/" + runNodeOne + ".ast.json"
	xTwo := `|0:0|warning|PF-REF-005|crossRef at doc.content[0].content[1] targets anchor "two-a" in node ` + runNodeTwo + `: target excluded from this composition`
	xExtra := `|0:0|warning|PF-REF-005|crossRef at doc.content[0].content[3] targets anchor "extra-a" in node ` + runNodeExtra + `: target excluded from this composition`
	cases := []struct {
		name, comp string
		edit       func(t *testing.T, dir string)
		blocked    bool
		want       []string
	}{
		{"merged all is clean", runCompAll, nil, false, nil},
		{"merged explicit excludes targets", runCompOnlyOne, nil, false, []string{nodeOne + xTwo, nodeOne + xExtra}},
		{"split: cross-unit ref is a warning", runCompSplit, nil, false, []string{nodeOne + xTwo, nodeOne + xExtra}},
		{"split part: refs inside one unit", runCompPartSplt, nil, false, []string{
			nodeOne + xExtra,
			`project.luz.json|0:0|warning|PF-RUN-000|composition ` + runCompPartSplt + `: unit "empty" (node ` + runNodeEmpty + `) has no content node and is skipped`,
		}},
		{"merged empty", runCompEmpty, nil, false, []string{
			`project.luz.json|0:0|warning|PF-RUN-000|composition ` + runCompEmpty + ` selects no content node; there is nothing to export`,
		}},
		// LW-188: every node of an explicit split composition was deleted: no unit at all.
		{"split explicit with no node left", runCompSplit, func(t *testing.T, dir string) {
			emptySelection(t, dir, runCompSplit)
		}, false, []string{
			`project.luz.json|0:0|warning|PF-RUN-000|composition ` + runCompSplit + ` selects no content node; there is nothing to export`,
		}},
		{"merged explicit with no node left", runCompOnlyOne, func(t *testing.T, dir string) {
			emptySelection(t, dir, runCompOnlyOne)
		}, false, []string{
			`project.luz.json|0:0|warning|PF-RUN-000|composition ` + runCompOnlyOne + ` selects no content node; there is nothing to export`,
		}},
		{"missing image in composition", runCompAll, func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "assets", "fig.png")); err != nil {
				t.Fatal(err)
			}
		}, true, []string{
			`nodes/` + runNodeTwo + `.ast.json|0:0|error|PF-AST-004|bookImage at doc.content[1] references "assets/fig.png", which is not found`,
		}},
		{"missing image outside composition", runCompOnlyOne, func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, "assets", "fig.png")); err != nil {
				t.Fatal(err)
			}
		}, false, []string{nodeOne + xTwo, nodeOne + xExtra}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := openRunFixture(t, func(dir string) {
				if tc.edit != nil {
					tc.edit(t, dir)
				}
			})
			rep := mustRun(t, NewRunner(s, nil), runProfile(domain.PreambleSourceSolver, tc.comp, "lualatex", ""))
			wantDiags(t, rep, tc.want...)
			if rep.Blocked != tc.blocked {
				t.Errorf("Blocked = %v, want %v", rep.Blocked, tc.blocked)
			}
		})
	}
}

func TestRunner_Split_PreambleCheckedPerUnitAndReportedOnce(t *testing.T) {
	t.Parallel()
	// \label{one-a} collides with node one's anchor only in the unit holding
	// node one; \ref{nowhere} fails in both units but is reported once.
	s, _ := openRunFixture(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "preambles", "custom.tex"), "\\AtBeginDocument{\\label{one-a}\\ref{nowhere}}\n")
	})
	rep := mustRun(t, NewRunner(s, nil), runProfile(domain.PreambleSourceCustomFile, runCompSplit, "lualatex", "preambles/custom.tex"))
	nodeOne := "nodes/" + runNodeOne + ".ast.json"
	wantDiags(t, rep,
		nodeOne+`|0:0|error|PF-REF-005|anchor "one-a" at doc.content[0] is defined 2 times in this composition`,
		nodeOne+`|0:0|warning|PF-REF-005|crossRef at doc.content[0].content[1] targets anchor "two-a" in node `+runNodeTwo+`: target excluded from this composition`,
		nodeOne+`|0:0|warning|PF-REF-005|crossRef at doc.content[0].content[3] targets anchor "extra-a" in node `+runNodeExtra+`: target excluded from this composition`,
		`preambles/custom.tex|1:18|error|PF-REF-005|\label{one-a} is defined 2 times in this composition`,
		`preambles/custom.tex|1:31|error|PF-REF-005|\ref{nowhere} targets a label that is not found`,
	)
}

func TestRunner_GeneratedTex(t *testing.T) {
	t.Parallel()
	fontspec := "\\usepackage{fontspec}\n"
	asm := func(calls *int, units *[][]string) TexAssembler {
		return func(_ context.Context, _ domain.ExportProfile, us []workspace.ResolvedUnit) (GeneratedFile, []GeneratedFile, error) {
			*calls++
			var bodies []GeneratedFile
			for _, u := range us {
				*units = append(*units, nodeIDs(u))
				name := "main.tex"
				if u.RootSlug != "" {
					name = "main-" + u.RootSlug + ".tex"
				}
				bodies = append(bodies, GeneratedFile{Name: name, Content: "\\input{p}\n\\begin{document}\n漢\n\\end{document}\n"})
			}
			return GeneratedFile{Name: "preamble.generated.tex", Content: fontspec}, bodies, nil
		}
	}
	t.Run("solver on pdflatex checks preamble and bodies", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		var calls int
		var units [][]string
		r := NewRunner(s, nil, WithTexAssembler(asm(&calls, &units)))
		rep := mustRun(t, r, runProfile(domain.PreambleSourceSolver, runCompPartSplt, "pdflatex", ""))
		if calls != 1 || !reflect.DeepEqual(units, [][]string{{runNodeOne, runNodeTwo}}) {
			t.Errorf("assembler calls %d with units %v, want 1 call with the non-empty unit", calls, units)
		}
		got := render(rep.Diagnostics)
		var files []string
		for _, d := range rep.Diagnostics {
			if d.RuleCode == engRuleCode {
				files = append(files, d.FilePath)
			}
		}
		if !reflect.DeepEqual(files, []string{"main-part.tex", "preamble.generated.tex"}) {
			t.Errorf("PF-ENG-001 files = %v, want body and generated preamble (diags %q)", files, got)
		}
		if !rep.Blocked {
			t.Error("Blocked = false, want true")
		}
	})
	t.Run("custom_file checks bodies only", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		var calls int
		var units [][]string
		r := NewRunner(s, nil, WithTexAssembler(asm(&calls, &units)))
		rep := mustRun(t, r, runProfile(domain.PreambleSourceCustomFile, runCompAll, "pdflatex", "preambles/clean.tex"))
		for _, d := range rep.Diagnostics {
			if d.FilePath != "main.tex" || d.RuleCode != engRuleCode {
				t.Errorf("unexpected diagnostic %q", render([]PreFlightDiagnostic{d}))
			}
		}
		if len(rep.Diagnostics) == 0 {
			t.Error("no PF-ENG-001 diagnostic on the generated body")
		}
	})
	t.Run("lualatex generated tex is clean", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		var calls int
		var units [][]string
		r := NewRunner(s, nil, WithTexAssembler(asm(&calls, &units)))
		wantDiags(t, mustRun(t, r, runProfile(domain.PreambleSourceSolver, runCompAll, "lualatex", "")))
		if calls != 1 {
			t.Errorf("assembler calls = %d, want 1", calls)
		}
	})
	t.Run("not called for epub or an empty composition", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		var calls int
		var units [][]string
		r := NewRunner(s, nil, WithTexAssembler(asm(&calls, &units)))
		epub := runProfile(domain.PreambleSourceSolver, runCompAll, "pdflatex", "")
		epub.TargetFormat = domain.FormatEPUB
		mustRun(t, r, epub)
		mustRun(t, r, runProfile(domain.PreambleSourceSolver, runCompEmpty, "pdflatex", ""))
		if calls != 0 {
			t.Errorf("assembler calls = %d, want 0", calls)
		}
	})
	t.Run("assembler error fails the run", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		boom := errors.New("boom")
		r := NewRunner(s, nil, WithTexAssembler(func(context.Context, domain.ExportProfile, []workspace.ResolvedUnit) (GeneratedFile, []GeneratedFile, error) {
			return GeneratedFile{}, nil, boom
		}))
		if _, err := r.Run(context.Background(), runProfile(domain.PreambleSourceSolver, runCompAll, "lualatex", "")); !errors.Is(err, boom) {
			t.Errorf("err = %v, want %v", err, boom)
		}
	})
}

// fixedAssembler returns an assembler that emits pre as the preamble and
// one body per unit, named as exporter.AssembleTex names them, with the
// content body.
func fixedAssembler(pre GeneratedFile, body string) TexAssembler {
	return func(_ context.Context, _ domain.ExportProfile, us []workspace.ResolvedUnit) (GeneratedFile, []GeneratedFile, error) {
		var bodies []GeneratedFile
		for _, u := range us {
			name := "main.tex"
			if u.RootSlug != "" {
				name = "main-" + u.RootSlug + ".tex"
			}
			bodies = append(bodies, GeneratedFile{Name: name, Content: body})
		}
		return pre, bodies, nil
	}
}

func TestRunner_GeneratedTex_RuleSet(t *testing.T) {
	t.Parallel()
	cases := []struct {
		src    domain.PreambleSourceKind
		custom string
		files  []string // generated files the generated rules see
	}{
		{domain.PreambleSourceSolver, "", []string{"preamble.generated.tex", "main-one.tex", "main-two.tex"}},
		{domain.PreambleSourcePluginPreset, "", []string{"preamble.generated.tex", "main-one.tex", "main-two.tex"}},
		{domain.PreambleSourceCustomFile, "preambles/clean.tex", []string{"main-one.tex", "main-two.tex"}},
	}
	for _, tc := range cases {
		t.Run(string(tc.src), func(t *testing.T) {
			t.Parallel()
			s, _ := openRunFixture(t, nil)
			rec := &fakeRecorder{}
			r := NewRunner(s, nil, WithTexAssembler(fixedAssembler(
				GeneratedFile{Name: "preamble.generated.tex", Content: "x"}, "x")))
			r.rules = fakeRules(rec, "")
			mustRun(t, r, runProfile(tc.src, runCompSplit, "lualatex", tc.custom))
			for _, code := range []string{engRuleCode, ordRuleCode, synRuleCode} {
				var files []string
				for _, c := range rec.byCode(code) {
					if c.file != tc.custom {
						files = append(files, c.file)
					}
				}
				if !reflect.DeepEqual(files, tc.files) {
					t.Errorf("%s generated files = %v, want %v", code, files, tc.files)
				}
			}
			// PF-DOC-006 never sees a generated file.
			for _, c := range rec.byCode(docRuleCode) {
				if c.file != tc.custom {
					t.Errorf("PF-DOC-006 ran on generated file %q", c.file)
				}
			}
		})
	}
}

func TestRunner_GeneratedTex_BrokenTexIsReported(t *testing.T) {
	t.Parallel()
	pre := GeneratedFile{Name: "preamble.generated.tex", Content: "\\documentclass{book}\n\\usepackage{hyperref}\n\\usepackage{geometry}\n"}
	body := "\\input{preamble.generated.tex}\n\\usepackage{ulem}\n\\begin{document}\n\\begin{itemize}\n\\item {a\n\\end{document}\n"
	run := func(t *testing.T, src domain.PreambleSourceKind, custom string) Report {
		s, _ := openRunFixture(t, nil)
		r := NewRunner(s, nil, WithTexAssembler(fixedAssembler(pre, body)))
		return mustRun(t, r, runProfile(src, runCompAll, "lualatex", custom))
	}
	bodyDiags := []string{
		`main.tex|2:1|warning|PF-ORD-002|package ulem is loaded without the normalem option, so it underlines every \emph`,
		`main.tex|5:7|error|PF-SYN-003|unclosed { with no matching } before the end of the file`,
		`main.tex|6:1|error|PF-SYN-003|\begin{itemize} (line 4, column 1) is ended by \end{document}`,
	}
	t.Run("solver checks preamble and body", func(t *testing.T) {
		t.Parallel()
		rep := run(t, domain.PreambleSourceSolver, "")
		// No PF-DOC-006 on \documentclass or \begin{document}.
		wantDiags(t, rep, append(slices.Clone(bodyDiags),
			`preamble.generated.tex|3:1|warning|PF-ORD-002|package geometry is loaded after hyperref; hyperref should be loaded after it`)...)
		if !rep.Blocked {
			t.Error("Blocked = false, want true")
		}
	})
	t.Run("custom_file checks the body only", func(t *testing.T) {
		t.Parallel()
		wantDiags(t, run(t, domain.PreambleSourceCustomFile, "preambles/clean.tex"), bodyDiags...)
	})
	t.Run("order is deterministic", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		r := NewRunner(s, nil, WithTexAssembler(fixedAssembler(pre, body)))
		p := runProfile(domain.PreambleSourceSolver, runCompSplit, "lualatex", "")
		want := mustRun(t, r, p)
		for range 20 {
			if got := mustRun(t, r, p); !reflect.DeepEqual(got, want) {
				t.Fatalf("run differs:\n got  %q\n want %q", render(got.Diagnostics), render(want.Diagnostics))
			}
		}
	})
}

// readGolden splits an exporter assemble golden (=== <file> headers) into
// the generated preamble and bodies.
func readGolden(t *testing.T, path string) (GeneratedFile, []GeneratedFile) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var files []GeneratedFile
	for _, ln := range strings.SplitAfter(string(data), "\n") {
		if h, ok := strings.CutPrefix(ln, "=== "); ok {
			name, _, _ := strings.Cut(strings.TrimSpace(h), " ")
			files = append(files, GeneratedFile{Name: name})
			continue
		}
		if len(files) > 0 {
			files[len(files)-1].Content += ln
		}
	}
	var pre GeneratedFile
	var bodies []GeneratedFile
	for _, f := range files {
		switch {
		case f.Name == "assets:":
		case strings.HasPrefix(f.Name, "main"):
			bodies = append(bodies, f)
		default:
			pre = f
		}
	}
	if pre.Name == "" || len(bodies) == 0 {
		t.Fatalf("%s: no preamble or body", path)
	}
	return pre, bodies
}

// TestRunner_GeneratedTex_GoldenOutputIsClean feeds the real solver and
// exporter.AssembleTex golden output (LW-049) to the runner: the generated-TeX
// rules must find nothing in it.
func TestRunner_GeneratedTex_GoldenOutputIsClean(t *testing.T) {
	t.Parallel()
	type goldenCase struct {
		name, engine, custom string
		src                  domain.PreambleSourceKind
		pre                  GeneratedFile
		bodies               []GeneratedFile
	}
	var cases []goldenCase
	add := func(name string, pre GeneratedFile, bodies []GeneratedFile, src domain.PreambleSourceKind, engine, custom string) {
		cases = append(cases, goldenCase{name: name, engine: engine, custom: custom, src: src, pre: pre, bodies: bodies})
	}
	for _, g := range []string{"merged", "split-per-node"} {
		pre, bodies := readGolden(t, filepath.Join("..", "exporter", "testdata", "assemble", g+".golden"))
		add("assemble/"+g, pre, bodies, domain.PreambleSourceSolver, "lualatex", "")
	}
	pre, bodies := readGolden(t, filepath.Join("..", "exporter", "testdata", "assemble", "custom-file.golden"))
	add("assemble/custom-file", pre, bodies, domain.PreambleSourceCustomFile, "lualatex", "preambles/clean.tex")
	solver, err := filepath.Glob(filepath.Join("..", "compiler", "solver", "testdata", "preamble_*.golden"))
	if err != nil || len(solver) == 0 {
		t.Fatalf("solver goldens: %v %v", solver, err)
	}
	_, mergedBodies := readGolden(t, filepath.Join("..", "exporter", "testdata", "assemble", "merged.golden"))
	for _, path := range solver {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		base := filepath.Base(path)
		engine := strings.Split(strings.TrimPrefix(base, "preamble_"), "_")[0]
		add("solver/"+base, GeneratedFile{Name: "preamble.generated.tex", Content: string(data)}, mergedBodies,
			domain.PreambleSourceSolver, engine, "")
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := openRunFixture(t, nil)
			r := NewRunner(s, nil, WithTexAssembler(func(context.Context, domain.ExportProfile, []workspace.ResolvedUnit) (GeneratedFile, []GeneratedFile, error) {
				return tc.pre, tc.bodies, nil
			}))
			rep := mustRun(t, r, runProfile(tc.src, runCompAll, tc.engine, tc.custom))
			for _, d := range rep.Diagnostics {
				if d.RuleCode == ordRuleCode || d.RuleCode == synRuleCode || d.RuleCode == docRuleCode {
					t.Errorf("finding on golden output: %q", render([]PreFlightDiagnostic{d}))
				}
			}
		})
	}
}

func TestRunner_Errors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("unknown preamble source", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		_, err := NewRunner(s, nil).Run(ctx, runProfile("inline", runCompAll, "lualatex", ""))
		if !errors.Is(err, ErrInvalidProfile) {
			t.Errorf("err = %v, want ErrInvalidProfile", err)
		}
	})
	t.Run("unknown composition", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		_, err := NewRunner(s, nil).Run(ctx, runProfile(domain.PreambleSourceSolver, "01JD00000000000000000000ZZ", "lualatex", ""))
		if !errors.Is(err, workspace.ErrCompositionNotFound) {
			t.Errorf("err = %v, want ErrCompositionNotFound", err)
		}
	})
	t.Run("no project open", func(t *testing.T) {
		t.Parallel()
		_, err := NewRunner(workspace.NewService(nil, nil), nil).Run(ctx, runProfile(domain.PreambleSourceSolver, runCompAll, "lualatex", ""))
		if !errors.Is(err, workspace.ErrProjectNotOpen) {
			t.Errorf("err = %v, want ErrProjectNotOpen", err)
		}
	})
	t.Run("canceled context", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		c, cancel := context.WithCancel(ctx)
		cancel()
		_, err := NewRunner(s, nil).Run(c, runProfile(domain.PreambleSourceSolver, runCompAll, "lualatex", ""))
		if !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want context.Canceled", err)
		}
	})
	t.Run("corrupt content document", func(t *testing.T) {
		t.Parallel()
		s, dir := openRunFixture(t, nil)
		writeFile(t, filepath.Join(dir, "nodes", runNodeExtra+".ast.json"), "{not json")
		_, err := NewRunner(s, nil).Run(ctx, runProfile(domain.PreambleSourceSolver, runCompOnlyOne, "lualatex", ""))
		if !errors.Is(err, workspace.ErrNodeFileCorrupt) {
			t.Errorf("err = %v, want ErrNodeFileCorrupt", err)
		}
	})
	t.Run("custom resolver error", func(t *testing.T) {
		t.Parallel()
		s, _ := openRunFixture(t, nil)
		boom := errors.New("boom")
		r := NewRunner(s, func(domain.ProjectManifest, string) ([]workspace.ResolvedUnit, error) { return nil, boom })
		if _, err := r.Run(ctx, runProfile(domain.PreambleSourceSolver, runCompAll, "lualatex", "")); !errors.Is(err, boom) {
			t.Errorf("err = %v, want %v", err, boom)
		}
	})
}

func TestRunner_ConcurrentRunsAreDeterministic(t *testing.T) {
	t.Parallel()
	s, _ := openRunFixture(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "preambles", "custom.tex"), "\\usepackage{fontspec}\n\\AtBeginDocument{\\ref{nowhere}}\n")
	})
	r := NewRunner(s, nil)
	p := runProfile(domain.PreambleSourceCustomFile, runCompSplit, "pdflatex", "preambles/custom.tex")
	want := mustRun(t, r, p)
	if !want.Blocked {
		t.Fatal("fixture should block")
	}
	var wg sync.WaitGroup
	errs := make(chan string, 50)
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := r.Run(context.Background(), p)
			if err != nil || !reflect.DeepEqual(got, want) {
				errs <- "concurrent run differs"
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}
}

// emptySelection rewrites composition id of the project in dir as an explicit selection with no
// node left, as deleting every selected node leaves it (LW-188).
func emptySelection(t *testing.T, dir, id string) {
	t.Helper()
	path := filepath.Join(dir, "project.luz.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range m["compositions"].([]any) {
		comp := c.(map[string]any)
		if comp["id"] == id {
			comp["selection"] = map[string]any{"strategy": "explicit", "nodeIds": []string{}, "respectExcludeFlag": false}
			found = true
		}
	}
	if !found {
		t.Fatalf("composition %s not in the fixture", id)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}
