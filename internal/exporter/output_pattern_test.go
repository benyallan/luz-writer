package exporter

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// fixedClock is the injected {date} reading used by every test.
var fixedClock = time.Date(2026, time.March, 9, 23, 59, 0, 0, time.UTC)

func vars() PatternVars {
	return PatternVars{ProjectSlug: "meu-livro", ProfileSlug: "a5-print", Date: fixedClock}
}

func TestResolveOutputPath_Tokens(t *testing.T) {
	root := t.TempDir()
	split := vars()
	split.NodeSlug = "capitulo-1"

	tests := []struct {
		name    string
		pattern string
		v       PatternVars
		want    string // relative to root, slash-separated
	}{
		{"default pattern", workspace.DefaultOutputPattern, vars(), "exports/meu-livro-a5-print.pdf"},
		{"all four tokens", "exports/{date}/{projectSlug}-{profileSlug}-{nodeSlug}.pdf", split,
			"exports/2026-03-09/meu-livro-a5-print-capitulo-1.pdf"},
		{"repeated token", "{projectSlug}/{projectSlug}.epub", vars(), "meu-livro/meu-livro.epub"},
		{"no tokens", "out/book.pdf", vars(), "out/book.pdf"},
		{"date only", "exports/{date}.zip", vars(), "exports/2026-03-09.zip"},
		{"cleaned", "exports//./{profileSlug}.pdf", vars(), "exports/a5-print.pdf"},
		{"unused empty values are fine", "x.pdf", PatternVars{}, "x.pdf"},
		{"slug with dots inside", "{profileSlug}.pdf", PatternVars{ProfileSlug: "v1..2"}, "v1..2.pdf"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveOutputPath(root, tt.pattern, tt.v)
			if err != nil {
				t.Fatalf("ResolveOutputPath(%q) error: %v", tt.pattern, err)
			}
			want := filepath.Join(root, filepath.FromSlash(tt.want))
			if got != want {
				t.Fatalf("ResolveOutputPath(%q) = %q, want %q", tt.pattern, got, want)
			}
		})
	}
}

func TestResolveOutputPath_DateUsesInjectedClockLocation(t *testing.T) {
	// 23:59 UTC on 9 March is already 10 March in UTC+3: {date} follows v.Date as given.
	v := vars()
	v.Date = fixedClock.In(time.FixedZone("UTC+3", 3*3600))
	got, err := ResolveOutputPath(t.TempDir(), "{date}.pdf", v)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(got) != "2026-03-10.pdf" {
		t.Fatalf("got %q, want 2026-03-10.pdf", filepath.Base(got))
	}
}

func TestResolveOutputPath_Errors(t *testing.T) {
	root := t.TempDir()
	withNode := func(node string) PatternVars { v := vars(); v.NodeSlug = node; return v }
	withProject := func(p string) PatternVars { v := vars(); v.ProjectSlug = p; return v }
	withProfile := func(p string) PatternVars { v := vars(); v.ProfileSlug = p; return v }

	tests := []struct {
		name    string
		pattern string
		v       PatternVars
		want    error
	}{
		// unknown and malformed tokens
		{"unknown token", "exports/{title}.pdf", vars(), ErrUnknownToken},
		{"wrong case", "exports/{ProjectSlug}.pdf", vars(), ErrUnknownToken},
		{"empty braces", "exports/{}.pdf", vars(), ErrUnknownToken},
		{"unclosed brace", "exports/{projectSlug.pdf", vars(), ErrUnknownToken},
		{"stray close", "exports/a}.pdf", vars(), ErrUnknownToken},
		{"nested braces", "exports/{{date}}.pdf", vars(), ErrUnknownToken},

		// path traversal (ERR_PATH_TRAVERSAL)
		{"parent dir", "../out.pdf", vars(), fsutil.ErrPathTraversal},
		{"parent dir inside", "exports/../../out.pdf", vars(), fsutil.ErrPathTraversal},
		{"absolute unix", "/tmp/out.pdf", vars(), fsutil.ErrPathTraversal},
		{"absolute windows", `C:\out.pdf`, vars(), fsutil.ErrPathTraversal},
		{"backslash parent", `..\out.pdf`, vars(), fsutil.ErrPathTraversal},
		{"slug is dotdot", "{profileSlug}/x.pdf", withProfile(".."), fsutil.ErrPathTraversal},
		{"slug containing dotdot path", "exports/{projectSlug}.pdf", withProject("../../etc"), fsutil.ErrPathTraversal},
		{"node slug with separator", "{nodeSlug}.pdf", withNode("a/b"), fsutil.ErrPathTraversal},
		{"node slug with backslash", "{nodeSlug}.pdf", withNode(`..\x`), fsutil.ErrPathTraversal},
		{"slug is dot", "{profileSlug}", withProfile("."), fsutil.ErrPathTraversal},
		{"slug with NUL", "{profileSlug}.pdf", withProfile("a\x00b"), fsutil.ErrPathTraversal},

		// split_per_node without {nodeSlug}
		{"split without nodeSlug", "exports/{projectSlug}.pdf", withNode("cap-1"), ErrMissingNodeSlugToken},

		// patterns that cannot name a file
		{"empty pattern", "", vars(), ErrInvalidOutputPattern},
		{"nodeSlug without value", "{nodeSlug}.pdf", vars(), ErrInvalidOutputPattern},
		{"date without clock", "{date}.pdf", PatternVars{}, ErrInvalidOutputPattern},
		{"empty project slug", "{projectSlug}.pdf", withProject(""), ErrInvalidOutputPattern},
		{"root itself", ".", vars(), ErrInvalidOutputPattern},
		{"trailing slash", "exports/", vars(), ErrInvalidOutputPattern},
		{"trailing slash after a token", "exports/{profileSlug}/", vars(), ErrInvalidOutputPattern},
		{"last segment is dot", "exports/.", vars(), ErrInvalidOutputPattern},
		{"last segment is dotdot", "exports/x/..", vars(), fsutil.ErrPathTraversal},
		{"backslash", `a\b.pdf`, vars(), fsutil.ErrPathTraversal},
		{"root via cleanup", "exports/..x/../", vars(), fsutil.ErrPathTraversal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveOutputPath(root, tt.pattern, tt.v)
			if !errors.Is(err, tt.want) {
				t.Fatalf("ResolveOutputPath(%q) = (%q, %v), want error wrapping %v", tt.pattern, got, err, tt.want)
			}
			if got != "" {
				t.Fatalf("ResolveOutputPath(%q) returned path %q with error", tt.pattern, got)
			}
		})
	}
}

func TestResolveOutputPath_SymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "exports")); err != nil {
		t.Fatal(err)
	}
	_, err := ResolveOutputPath(root, workspace.DefaultOutputPattern, vars())
	if !errors.Is(err, fsutil.ErrPathTraversal) {
		t.Fatalf("got %v, want ErrPathTraversal", err)
	}
}

func TestProjectSlug(t *testing.T) {
	// G-03 interim: projectSlug = workspace.Slugify(title).
	for title, want := range map[string]string{
		"Meu Livro: Edição Única": "meu-livro-edicao-unica",
		"":                        "untitled",
		"../../etc/passwd":        "etc-passwd",
	} {
		if got := ProjectSlug(title); got != want {
			t.Errorf("ProjectSlug(%q) = %q, want %q", title, got, want)
		}
		if got := ProjectSlug(title); got != workspace.Slugify(title) {
			t.Errorf("ProjectSlug(%q) differs from workspace.Slugify", title)
		}
	}
}

// --- ValidateProfile ---

const (
	mergedID = "01HZX0000000000000000000M1"
	splitID  = "01HZX0000000000000000000S1"
)

var testComps = []workspace.BuildComposition{
	{ID: mergedID, Name: "Book", Mode: workspace.ModeMerged, Selection: workspace.CompositionSelection{Strategy: workspace.StrategyAll}},
	{ID: splitID, Name: "Chapters", Mode: workspace.ModeSplitPerNode, Selection: workspace.CompositionSelection{Strategy: workspace.StrategyAll}},
}

func validPDF() workspace.ExportProfile {
	return workspace.NewDefaultPDFProfile("01HZX00000000000000000000P", "Print", "print", mergedID)
}

func TestValidateProfile_Valid(t *testing.T) {
	epub := validPDF()
	epub.TargetFormat = workspace.FormatEPUB
	epub.OutputPattern = "exports/{projectSlug}.epub"
	epub.PageGeometry = workspace.PageGeometry{} // D-23: zero geometry is fine for epub
	epub.EngineID = "no-such-engine"             // ignored for epub

	split := validPDF()
	split.CompositionID = splitID
	split.OutputPattern = "exports/{projectSlug}-{nodeSlug}-{date}.pdf"

	custom := validPDF()
	custom.TargetFormat = workspace.FormatTexBundle
	custom.OutputPattern = "exports/{profileSlug}.zip"
	custom.PreambleSource = workspace.PreambleSourceCustomFile
	custom.CustomPreamblePath = "preambles/custom.tex"

	bundleDir := custom
	bundleDir.OutputPattern = "exports/{projectSlug}-v1.2" // a directory bundle, any name

	upper := validPDF()
	upper.OutputPattern = "exports/{profileSlug}.PDF"

	preset := validPDF()
	preset.PreambleSource = workspace.PreambleSourcePluginPreset
	preset.SourcePresetID = "com.example.kdp/6x9"

	for name, p := range map[string]workspace.ExportProfile{
		"default pdf": validPDF(), "epub zero geometry": epub, "split with nodeSlug": split,
		"tex-bundle custom file": custom, "tex-bundle directory": bundleDir, "upper-case extension": upper, "plugin preset": preset,
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateProfile(p, testComps); err != nil {
				t.Fatalf("ValidateProfile: %v", err)
			}
		})
	}
}

func TestValidateProfile_Invalid(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(p *workspace.ExportProfile)
		field  string
		want   error // also required in addition to ErrInvalidProfile; nil for none
	}{
		{"unknown format", func(p *workspace.ExportProfile) { p.TargetFormat = "docx" }, "targetFormat", nil},
		{"missing composition", func(p *workspace.ExportProfile) { p.CompositionID = "01HZX0000000000000000000ZZ" }, "compositionId", nil},
		{"empty pattern", func(p *workspace.ExportProfile) { p.OutputPattern = "" }, "outputPattern", nil},
		{"unknown token", func(p *workspace.ExportProfile) { p.OutputPattern = "exports/{author}.pdf" }, "outputPattern", ErrUnknownToken},
		{"split without nodeSlug", func(p *workspace.ExportProfile) { p.CompositionID = splitID }, "outputPattern", ErrMissingNodeSlugToken},
		{"merged with nodeSlug", func(p *workspace.ExportProfile) { p.OutputPattern = "exports/{nodeSlug}.pdf" }, "outputPattern", nil},
		{"pattern ends in a folder", func(p *workspace.ExportProfile) { p.OutputPattern = "exports/" }, "outputPattern", ErrInvalidOutputPattern},
		{"pattern with a backslash", func(p *workspace.ExportProfile) { p.OutputPattern = `exports\a.pdf` }, "outputPattern", ErrInvalidOutputPattern},
		{"tex-bundle ends in a folder", func(p *workspace.ExportProfile) {
			p.TargetFormat, p.OutputPattern = workspace.FormatTexBundle, "exports/bundle/"
		}, "outputPattern", ErrInvalidOutputPattern},
		{"pdf named .epub", func(p *workspace.ExportProfile) { p.OutputPattern = "exports/x.epub" }, "outputPattern", ErrInvalidOutputPattern},
		{"pdf without extension", func(p *workspace.ExportProfile) { p.OutputPattern = "exports/{projectSlug}" }, "outputPattern", ErrInvalidOutputPattern},
		{"epub named .pdf", func(p *workspace.ExportProfile) {
			p.TargetFormat, p.OutputPattern = workspace.FormatEPUB, "{projectSlug}.pdf"
		}, "outputPattern", ErrInvalidOutputPattern},
		{"custom file without path", func(p *workspace.ExportProfile) { p.PreambleSource = workspace.PreambleSourceCustomFile }, "customPreamblePath", nil},
		{"unknown preamble source", func(p *workspace.ExportProfile) { p.PreambleSource = "inline" }, "preambleSource", nil},
		{"pdf zero geometry", func(p *workspace.ExportProfile) { p.PageGeometry = workspace.PageGeometry{} }, "pageGeometry", workspace.ErrInvalidPageGeometry},
		{"tex-bundle zero geometry", func(p *workspace.ExportProfile) {
			p.TargetFormat = workspace.FormatTexBundle
			p.PageGeometry = workspace.PageGeometry{}
		}, "pageGeometry", workspace.ErrInvalidPageGeometry},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := validPDF()
			tt.mutate(&p)
			err := ValidateProfile(p, testComps)
			if !errors.Is(err, ErrInvalidProfile) {
				t.Fatalf("got %v, want error wrapping ErrInvalidProfile", err)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Fatalf("got %v, want error wrapping %v", err, tt.want)
			}
			if !strings.Contains(err.Error(), tt.field+":") {
				t.Fatalf("error %q does not name field %q", err, tt.field)
			}
		})
	}
}

// Patterns the export always refuses are refused when the profile is saved (LW-179).
func TestValidateProfile_OutputTarget(t *testing.T) {
	const bundle = workspace.FormatTexBundle
	for _, c := range []struct {
		pattern, format string
		want            error // nil: valid
	}{
		{"nodes/x.pdf", "", ErrInvalidOutputPattern},
		{"Assets/{projectSlug}.pdf", "", ErrInvalidOutputPattern},
		{"./preambles//x.pdf", "", ErrInvalidOutputPattern},
		{"build/sub/x.pdf", "", ErrInvalidOutputPattern},
		{"assets", bundle, ErrInvalidOutputPattern},
		{"Project.luz.JSON", bundle, ErrInvalidOutputPattern},
		{"exports/.pdf", "", ErrInvalidOutputPattern},
		{"exports/.ZIP", bundle, ErrInvalidOutputPattern},
		{"/x.pdf", "", fsutil.ErrPathTraversal},
		{"C:/x.pdf", "", fsutil.ErrPathTraversal},
		{"a/../x.pdf", "", fsutil.ErrPathTraversal},
		{"assets./x.pdf", "", fsutil.ErrPathTraversal},
		{"assets /x.pdf", "", fsutil.ErrPathTraversal},
		{"exports/{date}.", bundle, fsutil.ErrPathTraversal},
		{"exports/bundle ", bundle, fsutil.ErrPathTraversal},
		{"exports/nul.pdf", "", fsutil.ErrPathTraversal},

		{"nodes.pdf", "", nil},
		{"exports/nodes/x.pdf", "", nil},
		{"my-assets/x.pdf", "", nil},
		{"{projectSlug}/x.pdf", "", nil}, // the value is checked when it is exported
		{"exports/build", bundle, nil},
		{"exports/project.luz.json", bundle, nil},
	} {
		p := validPDF()
		p.OutputPattern = c.pattern
		if c.format != "" {
			p.TargetFormat = c.format
		}
		err := ValidateProfile(p, testComps)
		if c.want == nil {
			if err != nil {
				t.Errorf("%q: %v", c.pattern, err)
			}
			continue
		}
		if !errors.Is(err, ErrInvalidProfile) || !errors.Is(err, c.want) || !strings.Contains(err.Error(), "outputPattern:") {
			t.Errorf("%q: err = %v, want ErrInvalidProfile and %v", c.pattern, err, c.want)
		}
	}
}

func TestReservedTarget(t *testing.T) {
	for _, c := range []struct {
		path      string
		file, dir bool // reserved for a file, for a directory
	}{
		{".", true, true},
		{"project.luz.json", true, true},
		{"PROJECT.luz.json. ", true, true},
		{"assets", false, true},
		{"assets.", false, true},
		{"assets./fig.pdf", true, true},
		{"assets /fig.pdf", true, true},
		{"Nodes. ./x", true, true},
		{"exports/assets", false, false},
		{"exports/project.luz.json", false, false},
		{"assets.d/x", false, false},
	} {
		if got := reservedTarget(c.path, false) != ""; got != c.file {
			t.Errorf("%q as a file: reserved = %v, want %v", c.path, got, c.file)
		}
		if got := reservedTarget(c.path, true) != ""; got != c.dir {
			t.Errorf("%q as a directory: reserved = %v, want %v", c.path, got, c.dir)
		}
	}
}

func TestValidateProfile_CollectsAllProblems(t *testing.T) {
	p := workspace.ExportProfile{TargetFormat: "docx", CompositionID: "nope", OutputPattern: "{x}", PreambleSource: "inline"}
	err := ValidateProfile(p, nil)
	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) {
		t.Fatalf("got %T %v, want a joined error", err, err)
	}
	if n := len(joined.Unwrap()); n != 4 {
		t.Fatalf("got %d problems (%v), want 4", n, err)
	}
	if !errors.Is(err, ErrUnknownToken) {
		t.Fatalf("got %v, want ErrUnknownToken among the problems", err)
	}
}
