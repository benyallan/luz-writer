package workspace_test

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

func TestNewDefaultPDFProfile(t *testing.T) {
	got := workspace.NewDefaultPDFProfile("01JPROFILE0000000000000000", "Print", "print", "01JCOMPOSITION000000000000")
	want := workspace.ExportProfile{
		ID:             "01JPROFILE0000000000000000",
		Name:           "Print",
		Slug:           "print",
		EnabledInBatch: true,
		CompositionID:  "01JCOMPOSITION000000000000",
		TargetFormat:   "pdf",
		OutputPattern:  "exports/{projectSlug}-{profileSlug}.pdf",
		EngineID:       "lualatex",
		PreambleSource: workspace.PreambleSourceSolver,
		PageGeometry: workspace.PageGeometry{
			TrimWidthMm:    148,
			TrimHeightMm:   210,
			BleedMm:        0,
			MarginTopMm:    20,
			MarginBottomMm: 25,
			MarginInnerMm:  22,
			MarginOuterMm:  18,
			MirrorMargins:  true,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NewDefaultPDFProfile mismatch\n got: %+v\nwant: %+v", got, want)
	}
	if err := got.PageGeometry.Validate(); err != nil {
		t.Fatalf("default geometry must be valid: %v", err)
	}
	if !got.UsesTeX() {
		t.Fatal("default PDF profile must use TeX")
	}
	if got.PreambleValues != nil || got.AnnotationLayers != nil || got.PluginData != nil {
		t.Fatal("default profile must leave optional maps nil")
	}
}

func TestPageGeometryPaperSize(t *testing.T) {
	tests := []struct {
		name         string
		g            workspace.PageGeometry
		wantW, wantH float64
	}{
		{"no bleed", workspace.PageGeometry{TrimWidthMm: 148, TrimHeightMm: 210}, 148, 210},
		{"3mm bleed", workspace.PageGeometry{TrimWidthMm: 152.4, TrimHeightMm: 228.6, BleedMm: 3}, 158.4, 234.6},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.g.PaperWidthMm(); math.Abs(got-tt.wantW) > 1e-9 {
				t.Errorf("PaperWidthMm = %v, want %v", got, tt.wantW)
			}
			if got := tt.g.PaperHeightMm(); math.Abs(got-tt.wantH) > 1e-9 {
				t.Errorf("PaperHeightMm = %v, want %v", got, tt.wantH)
			}
		})
	}
}

func TestPageGeometryValidate(t *testing.T) {
	valid := workspace.NewDefaultPDFProfile("", "", "", "").PageGeometry
	with := func(mut func(*workspace.PageGeometry)) workspace.PageGeometry {
		g := valid
		mut(&g)
		return g
	}
	tests := []struct {
		name    string
		g       workspace.PageGeometry
		wantErr bool
	}{
		{"default", valid, false},
		{"zero margins and bleed", workspace.PageGeometry{TrimWidthMm: 100, TrimHeightMm: 100}, false},
		{"with bleed", with(func(g *workspace.PageGeometry) { g.BleedMm = 3 }), false},
		{"zero trim width", with(func(g *workspace.PageGeometry) { g.TrimWidthMm = 0 }), true},
		{"negative trim width", with(func(g *workspace.PageGeometry) { g.TrimWidthMm = -148 }), true},
		{"zero trim height", with(func(g *workspace.PageGeometry) { g.TrimHeightMm = 0 }), true},
		{"negative trim height", with(func(g *workspace.PageGeometry) { g.TrimHeightMm = -1 }), true},
		{"negative bleed", with(func(g *workspace.PageGeometry) { g.BleedMm = -0.5 }), true},
		{"negative top margin", with(func(g *workspace.PageGeometry) { g.MarginTopMm = -1 }), true},
		{"negative bottom margin", with(func(g *workspace.PageGeometry) { g.MarginBottomMm = -1 }), true},
		{"negative inner margin", with(func(g *workspace.PageGeometry) { g.MarginInnerMm = -1 }), true},
		{"negative outer margin", with(func(g *workspace.PageGeometry) { g.MarginOuterMm = -1 }), true},
		{"inner+outer equal trim width", with(func(g *workspace.PageGeometry) { g.MarginInnerMm, g.MarginOuterMm = 74, 74 }), true},
		{"inner+outer wider than trim", with(func(g *workspace.PageGeometry) { g.MarginInnerMm = 140 }), true},
		{"top+bottom equal trim height", with(func(g *workspace.PageGeometry) { g.MarginTopMm, g.MarginBottomMm = 105, 105 }), true},
		{"top+bottom taller than trim", with(func(g *workspace.PageGeometry) { g.MarginBottomMm = 200 }), true},
		{"NaN trim width", with(func(g *workspace.PageGeometry) { g.TrimWidthMm = math.NaN() }), true},
		{"infinite trim height", with(func(g *workspace.PageGeometry) { g.TrimHeightMm = math.Inf(1) }), true},
		{"NaN bleed", with(func(g *workspace.PageGeometry) { g.BleedMm = math.NaN() }), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.g.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil && !errors.Is(err, workspace.ErrInvalidPageGeometry) {
				t.Fatalf("error %v does not wrap ErrInvalidPageGeometry", err)
			}
		})
	}
}

func TestExportProfileUsesTeX(t *testing.T) {
	tests := []struct {
		format string
		want   bool
	}{
		{workspace.FormatPDF, true},
		{workspace.FormatTexBundle, true},
		{workspace.FormatEPUB, false},
		{"", false},
		{"docx", false},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			p := workspace.ExportProfile{TargetFormat: tt.format}
			if got := p.UsesTeX(); got != tt.want {
				t.Errorf("UsesTeX() for %q = %v, want %v", tt.format, got, tt.want)
			}
		})
	}
}
