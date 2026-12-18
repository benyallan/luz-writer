package workspace_test

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// spec01Manifest is the example of specs/01 §2 with its mode set to the D-01
// canonical "split_per_node" (the spec text says "split_per_root_selection").
const spec01Manifest = `{
  "schemaVersion": "1.0.0",
  "projectId": "01JXXXXXXXXXXXXXXXXXXXXXXX",
  "title": "Título da Obra Temática",
  "subtitle": "Subtítulo Opcional",
  "authors": [{ "name": "Nome do Autor", "role": "author" }],
  "defaultLanguage": "pt-BR",
  "engineConfig": { "defaultEngine": "lualatex", "preambleOptions": {}, "customPreambleFile": null },
  "tree": [
    {
      "id": "01JXXXXXXXXXXXXXXXXXXXXX01", "title": "Livro I — Gênesis", "slug": "livro-01-genesis",
      "role": "book", "hasContent": true, "excludeFromDefaultBuild": false, "pluginData": {},
      "children": [
        {
          "id": "01JXXXXXXXXXXXXXXXXXXXXX02", "title": "Capítulo 1", "slug": "genesis-cap-01",
          "role": "chapter", "hasContent": true, "excludeFromDefaultBuild": false, "pluginData": {},
          "children": []
        }
      ]
    }
  ],
  "compositions": [
    { "id": "01JXXXXXXXXXXXXXXXXXXXXX10", "name": "Obra Completa (Volume Único)", "mode": "merged",
      "selection": { "strategy": "all", "nodeIds": [], "respectExcludeFlag": true } },
    { "id": "01JXXXXXXXXXXXXXXXXXXXXX11", "name": "Todos os Livros Separados", "mode": "split_per_node",
      "selection": { "strategy": "explicit", "nodeIds": ["01JXXXXXXXXXXXXXXXXXXXXX01"], "respectExcludeFlag": true } }
  ],
  "exportProfiles": [],
  "pluginData": {}
}`

func decodeManifest(t *testing.T, data []byte) workspace.ProjectManifest {
	t.Helper()
	var m workspace.ProjectManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	return m
}

func TestValidateManifest_Spec01Example_Valid(t *testing.T) {
	t.Parallel()
	m := decodeManifest(t, []byte(spec01Manifest))
	if err := workspace.ValidateManifest(m); err != nil {
		t.Fatalf("spec 01 example must validate, got %v", err)
	}
}

func TestValidateManifest_FullFixture_Valid(t *testing.T) {
	t.Parallel()
	// The LW-008 fixture includes an EPUB profile with an all-zero page
	// geometry: geometry is only checked for profiles that go through TeX.
	m := decodeManifest(t, readFixture(t))
	if err := workspace.ValidateManifest(m); err != nil {
		t.Fatalf("full fixture must validate, got %v", err)
	}
}

const (
	idProject = "01JD000000000000000000000P"
	idNodeA   = "01JD000000000000000000000A"
	idNodeB   = "01JD000000000000000000000B"
	idNodeC   = "01JD000000000000000000000C"
	idCompAll = "01JD0000000000000000000010"
	idCompExp = "01JD0000000000000000000011"
	idProfPDF = "01JD0000000000000000000020"
	idProfEPB = "01JD0000000000000000000021"
	idMissing = "01JD00000000000000000000ZZ"
)

// validManifest is a small manifest that passes every rule; each table case
// breaks exactly the rule it tests.
func validManifest() workspace.ProjectManifest {
	pdf := workspace.NewDefaultPDFProfile(idProfPDF, "Print", "print", idCompAll)
	epub := workspace.ExportProfile{
		ID: idProfEPB, Name: "EPUB", Slug: "epub", CompositionID: idCompExp,
		TargetFormat: workspace.FormatEPUB, OutputPattern: "exports/{projectSlug}.epub",
		PreambleSource: workspace.PreambleSourceSolver,
	}
	return workspace.ProjectManifest{
		SchemaVersion:   workspace.SchemaVersion,
		ProjectID:       idProject,
		Title:           "Book",
		DefaultLanguage: "pt-BR",
		EngineConfig:    workspace.EngineConfiguration{DefaultEngine: "lualatex"},
		Tree: []workspace.NodeItem{
			{ID: idNodeA, Title: "Part", Slug: "part", Children: []workspace.NodeItem{
				{ID: idNodeB, Title: "One", Slug: "one", HasContent: true},
				{ID: idNodeC, Title: "Two", Slug: "two", HasContent: true},
			}},
		},
		Compositions: []workspace.BuildComposition{
			{ID: idCompAll, Name: "All", Mode: workspace.ModeMerged,
				Selection: workspace.CompositionSelection{Strategy: workspace.StrategyAll}},
			{ID: idCompExp, Name: "Some", Mode: workspace.ModeSplitPerNode,
				Selection: workspace.CompositionSelection{Strategy: workspace.StrategyExplicit, NodeIDs: []string{idNodeB, idNodeC}}},
		},
		ExportProfiles: []workspace.ExportProfile{pdf, epub},
	}
}

func paths(err error) []string {
	var ves workspace.ValidationErrors
	if !errors.As(err, &ves) {
		return nil
	}
	out := make([]string, len(ves))
	for i, e := range ves {
		out[i] = e.Path
	}
	return out
}

func TestValidateManifest_Rules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(m *workspace.ProjectManifest)
		want   []string
	}{
		{"valid", func(*workspace.ProjectManifest) {}, nil},
		{"schema version", func(m *workspace.ProjectManifest) { m.SchemaVersion = "2.0.0" },
			[]string{"schemaVersion"}},
		{"project id not ULID", func(m *workspace.ProjectManifest) { m.ProjectID = "project-1" },
			[]string{"projectId"}},
		{"lowercase ULID rejected", func(m *workspace.ProjectManifest) { m.Tree[0].ID = strings.ToLower(idNodeA) },
			[]string{"tree[0].id"}},
		{"node id not ULID", func(m *workspace.ProjectManifest) { m.Tree[0].ID = "" },
			[]string{"tree[0].id"}},
		// The explicit selection still points at idNodeC, which is now gone.
		{"duplicate node id", func(m *workspace.ProjectManifest) { m.Tree[0].Children[1].ID = idNodeB },
			[]string{"tree[0].children[1].id", "compositions[1].selection.nodeIds[1]"}},
		{"node id reused by composition", func(m *workspace.ProjectManifest) {
			m.Compositions[0].ID = idNodeA
			m.ExportProfiles[0].CompositionID = idNodeA
		}, []string{"compositions[0].id"}},
		{"composition id not ULID", func(m *workspace.ProjectManifest) {
			m.Compositions[1].ID = "x"
			m.ExportProfiles[1].CompositionID = "x"
		}, []string{"compositions[1].id"}},
		// Profile 1 still points at idCompExp, which is now gone.
		{"duplicate composition id", func(m *workspace.ProjectManifest) { m.Compositions[1].ID = idCompAll },
			[]string{"compositions[1].id", "exportProfiles[1].compositionId"}},
		{"profile id not ULID", func(m *workspace.ProjectManifest) { m.ExportProfiles[0].ID = "pdf" },
			[]string{"exportProfiles[0].id"}},
		{"duplicate profile id", func(m *workspace.ProjectManifest) { m.ExportProfiles[1].ID = idProfPDF },
			[]string{"exportProfiles[1].id"}},
		{"no content node", func(m *workspace.ProjectManifest) {
			m.Tree[0].Children[0].HasContent = false
			m.Tree[0].Children[1].HasContent = false
		}, []string{"tree"}},
		{"empty tree", func(m *workspace.ProjectManifest) {
			m.Tree = nil
			m.Compositions[1].Selection.NodeIDs = nil
		}, []string{"tree"}},
		{"node listed twice in a selection", func(m *workspace.ProjectManifest) {
			m.Compositions[1].Selection.NodeIDs = []string{idNodeB, idNodeC, idNodeB}
		}, []string{"compositions[1].selection.nodeIds[2]"}},
		{"child listed after its parent", func(m *workspace.ProjectManifest) {
			m.Compositions[1].Selection.NodeIDs = []string{idNodeA, idNodeB}
		}, []string{"compositions[1].selection.nodeIds[1]"}},
		{"child listed before its parent", func(m *workspace.ProjectManifest) {
			m.Compositions[1].Selection.NodeIDs = []string{idNodeC, idNodeA}
		}, []string{"compositions[1].selection.nodeIds[0]"}},
		{"grandchild listed with its grandparent", func(m *workspace.ProjectManifest) {
			m.Tree[0].Children[0].Children = []workspace.NodeItem{{ID: idMissing, Title: "Deep", Slug: "deep"}}
			m.Compositions[1].Selection.NodeIDs = []string{idMissing, idNodeA}
		}, []string{"compositions[1].selection.nodeIds[0]"}},
		{"siblings and a lone parent are fine", func(m *workspace.ProjectManifest) {
			m.Compositions[0].Selection = workspace.CompositionSelection{Strategy: workspace.StrategyExplicit, NodeIDs: []string{idNodeA}}
		}, nil},
		{"duplicate node slug across levels", func(m *workspace.ProjectManifest) { m.Tree[0].Children[1].Slug = "part" },
			[]string{"tree[0].children[1].slug"}},
		{"empty node slug", func(m *workspace.ProjectManifest) { m.Tree[0].Children[0].Slug = "" },
			[]string{"tree[0].children[0].slug"}},
		{"duplicate profile slug", func(m *workspace.ProjectManifest) { m.ExportProfiles[1].Slug = "print" },
			[]string{"exportProfiles[1].slug"}},
		{"profile slug may equal a node slug", func(m *workspace.ProjectManifest) { m.ExportProfiles[1].Slug = "part" },
			nil},
		{"legacy mode name", func(m *workspace.ProjectManifest) { m.Compositions[1].Mode = "split_per_root_selection" },
			[]string{"compositions[1].mode"}},
		{"bad strategy", func(m *workspace.ProjectManifest) { m.Compositions[0].Selection.Strategy = "some" },
			[]string{"compositions[0].selection.strategy"}},
		{"explicit node missing", func(m *workspace.ProjectManifest) { m.Compositions[1].Selection.NodeIDs[1] = idMissing },
			[]string{"compositions[1].selection.nodeIds[1]"}},
		{"profile composition missing", func(m *workspace.ProjectManifest) { m.ExportProfiles[0].CompositionID = idMissing },
			[]string{"exportProfiles[0].compositionId"}},
		{"bad target format", func(m *workspace.ProjectManifest) { m.ExportProfiles[1].TargetFormat = "docx" },
			[]string{"exportProfiles[1].targetFormat"}},
		{"bad preamble source", func(m *workspace.ProjectManifest) { m.ExportProfiles[0].PreambleSource = "inline" },
			[]string{"exportProfiles[0].preambleSource"}},
		{"custom file without path", func(m *workspace.ProjectManifest) {
			m.ExportProfiles[0].PreambleSource = workspace.PreambleSourceCustomFile
		}, []string{"exportProfiles[0].customPreamblePath"}},
		{"custom file with path", func(m *workspace.ProjectManifest) {
			m.ExportProfiles[0].PreambleSource = workspace.PreambleSourceCustomFile
			m.ExportProfiles[0].CustomPreamblePath = "preambles/custom.tex"
		}, nil},
		{"pdf geometry trim", func(m *workspace.ProjectManifest) { m.ExportProfiles[0].PageGeometry.TrimWidthMm = 0 },
			[]string{"exportProfiles[0].pageGeometry.trimWidthMm"}},
		{"pdf geometry negative margin", func(m *workspace.ProjectManifest) { m.ExportProfiles[0].PageGeometry.MarginOuterMm = -1 },
			[]string{"exportProfiles[0].pageGeometry.marginOuterMm"}},
		{"pdf geometry NaN bleed", func(m *workspace.ProjectManifest) { m.ExportProfiles[0].PageGeometry.BleedMm = math.NaN() },
			[]string{"exportProfiles[0].pageGeometry.bleedMm"}},
		{"pdf geometry horizontal margins too wide", func(m *workspace.ProjectManifest) { m.ExportProfiles[0].PageGeometry.MarginInnerMm = 200 },
			[]string{"exportProfiles[0].pageGeometry.marginInnerMm"}},
		{"pdf geometry vertical margins too tall", func(m *workspace.ProjectManifest) { m.ExportProfiles[0].PageGeometry.MarginTopMm = 300 },
			[]string{"exportProfiles[0].pageGeometry.marginTopMm"}},
		{"tex-bundle geometry checked", func(m *workspace.ProjectManifest) {
			m.ExportProfiles[1].TargetFormat = workspace.FormatTexBundle
		}, []string{"exportProfiles[1].pageGeometry.trimWidthMm"}},
		{"epub geometry ignored", func(m *workspace.ProjectManifest) { m.ExportProfiles[1].PageGeometry.MarginTopMm = -5 },
			nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := validManifest()
			tc.mutate(&m)
			err := workspace.ValidateManifest(m)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("want nil error, got %v", err)
				}
				return
			}
			if got := paths(err); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("paths = %q, want %q (err: %v)", got, tc.want, err)
			}
		})
	}
}

func TestValidateManifest_CollectsEveryError(t *testing.T) {
	t.Parallel()
	m := validManifest()
	m.SchemaVersion = ""
	m.Tree[0].Children[0].Slug = "two"
	m.Compositions[0].Mode = "zip"
	m.Compositions[1].Selection.NodeIDs = []string{idMissing}
	m.ExportProfiles[0].TargetFormat = "html"
	m.ExportProfiles[0].PageGeometry.TrimHeightMm = -1
	m.ExportProfiles[1].CompositionID = ""

	want := []string{
		"schemaVersion",
		"tree[0].children[1].slug",
		"compositions[0].mode",
		"compositions[1].selection.nodeIds[0]",
		"exportProfiles[0].targetFormat",
		"exportProfiles[1].compositionId",
	}
	err := workspace.ValidateManifest(m)
	if got := paths(err); !reflect.DeepEqual(got, want) {
		// targetFormat "html" is not a TeX format, so geometry is skipped.
		t.Fatalf("paths = %q, want %q", got, want)
	}
	if !strings.HasPrefix(err.Error(), "6 validation errors: schemaVersion: ") {
		t.Fatalf("unexpected message %q", err.Error())
	}
}

func TestValidateManifest_GeometryWrapsSentinel(t *testing.T) {
	t.Parallel()
	m := validManifest()
	m.ExportProfiles = append(m.ExportProfiles, m.ExportProfiles[0])
	m.ExportProfiles[2].ID = "01JD0000000000000000000022"
	m.ExportProfiles[2].Slug = "print-2"
	m.ExportProfiles[2].PageGeometry.MarginInnerMm = 140

	err := workspace.ValidateManifest(m)
	if !errors.Is(err, workspace.ErrInvalidPageGeometry) {
		t.Fatalf("errors.Is(err, ErrInvalidPageGeometry) = false for %v", err)
	}
	var ves workspace.ValidationErrors
	if !errors.As(err, &ves) || len(ves) != 1 {
		t.Fatalf("want one ValidationError, got %v", err)
	}
	ve := ves[0]
	if ve.Path != "exportProfiles[2].pageGeometry.marginInnerMm" {
		t.Fatalf("path = %q", ve.Path)
	}
	if !errors.Is(ve, workspace.ErrInvalidPageGeometry) {
		t.Fatal("single ValidationError must wrap ErrInvalidPageGeometry")
	}
	if !strings.Contains(ve.Message, "marginInnerMm+marginOuterMm") {
		t.Fatalf("message = %q", ve.Message)
	}
}

func TestValidateManifest_OtherErrorsDoNotWrapGeometrySentinel(t *testing.T) {
	t.Parallel()
	m := validManifest()
	m.SchemaVersion = "0"
	err := workspace.ValidateManifest(m)
	if err == nil || errors.Is(err, workspace.ErrInvalidPageGeometry) {
		t.Fatalf("unexpected error %v", err)
	}
	if err.Error() != `schemaVersion: must be "1.0.0", got "0"` {
		t.Fatalf("message = %q", err.Error())
	}
}

func TestValidateManifest_DoesNotMutateInput(t *testing.T) {
	t.Parallel()
	m := validManifest()
	m.Tree[0].Slug = ""
	before := validManifest()
	before.Tree[0].Slug = ""
	_ = workspace.ValidateManifest(m)
	if !reflect.DeepEqual(m, before) {
		t.Fatal("ValidateManifest changed its input")
	}
}

// LW-128: the overlap error names the composition and both nodes.
func TestValidateManifest_SelectionOverlapMessage(t *testing.T) {
	t.Parallel()
	m := validManifest()
	m.Compositions[1].Selection.NodeIDs = []string{idNodeA, idNodeC, idNodeA}
	var ves workspace.ValidationErrors
	if !errors.As(workspace.ValidateManifest(m), &ves) || len(ves) != 2 {
		t.Fatalf("errors = %v", ves)
	}
	for _, want := range []string{idCompExp, idNodeC, idNodeA} {
		if !strings.Contains(ves[0].Message, want) {
			t.Errorf("overlap message %q lacks %s", ves[0].Message, want)
		}
	}
	if !strings.Contains(ves[1].Message, "twice") || !strings.Contains(ves[1].Message, idCompExp) {
		t.Errorf("duplicate message = %q", ves[1].Message)
	}
}
