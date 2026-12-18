package workspace_test

import (
	"slices"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

func TestNormalizeSelections_DropsRepeatsAndNestedIDs(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		ids     []string
		want    []string
		changed bool
	}{
		{"clean", []string{idNodeB, idNodeC}, []string{idNodeB, idNodeC}, false},
		{"repeat", []string{idNodeB, idNodeC, idNodeB}, []string{idNodeB, idNodeC}, true},
		{"child after parent", []string{idNodeA, idNodeB}, []string{idNodeA}, true},
		{"child before parent", []string{idNodeC, idNodeA}, []string{idNodeA}, true},
		{"grandchild", []string{idMissing, idNodeA}, []string{idNodeA}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := validManifest()
			m.Tree[0].Children[0].Children = []workspace.NodeItem{{ID: idMissing, Title: "Deep", Slug: "deep"}}
			m.Compositions[1].Selection.NodeIDs = slices.Clone(tc.ids)
			if got := workspace.NormalizeSelections(&m); got != tc.changed {
				t.Errorf("changed = %v, want %v", got, tc.changed)
			}
			if got := m.Compositions[1].Selection.NodeIDs; !slices.Equal(got, tc.want) {
				t.Errorf("nodeIds = %v, want %v", got, tc.want)
			}
			if err := workspace.ValidateManifest(m); err != nil {
				t.Errorf("normalized manifest is invalid: %v", err)
			}
		})
	}
}

func TestNormalizeSelections_LeavesAllAndMissingIDs(t *testing.T) {
	t.Parallel()
	m := validManifest()
	m.Compositions[0].Selection.NodeIDs = []string{idNodeA, idNodeA} // strategy all: ignored
	m.Compositions[1].Selection.NodeIDs = []string{idNodeB, "01JD00000000000000000000YY"}
	if workspace.NormalizeSelections(&m) {
		t.Error("changed = true")
	}
	if len(m.Compositions[0].Selection.NodeIDs) != 2 || len(m.Compositions[1].Selection.NodeIDs) != 2 {
		t.Errorf("selections changed: %+v", m.Compositions)
	}
}
