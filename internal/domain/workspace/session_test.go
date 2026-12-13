package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }

func sizes(a, b float64) *[2]float64 { return &[2]float64{a, b} }

func tabGroup(id string, active *string, tabs ...WorkspaceTab) *LayoutNode {
	return &LayoutNode{Type: LayoutTabGroup, ID: id, Tabs: tabs, ActiveTabID: active}
}

func tab(id, kind string) WorkspaceTab {
	return WorkspaceTab{ID: id, Kind: kind, TargetID: "target-" + id, Title: "Tab " + id}
}

func split(id, dir string, sz *[2]float64, first, second *LayoutNode) *LayoutNode {
	return &LayoutNode{Type: LayoutSplit, ID: id, Direction: dir, Sizes: sz, First: first, Second: second}
}

// TestSessionState_NestedFixtureRoundTrips decodes a 3-level split/tabGroup
// session written in the TS shape (JSON.stringify(state, null, 2)) and checks
// that re-encoding it gives the same bytes.
func TestSessionState_NestedFixtureRoundTrips(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "session_nested.json"))
	if err != nil {
		t.Fatal(err)
	}

	dec := json.NewDecoder(bytes.NewReader(want))
	dec.DisallowUnknownFields()
	var s WorkspaceSessionState
	if err := dec.Decode(&s); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if err := s.Layout.Validate(); err != nil {
		t.Fatalf("layout.Validate: %v", err)
	}
	for i, w := range s.CompanionWindows {
		if err := w.Layout.Validate(); err != nil {
			t.Fatalf("companionWindows[%d].layout.Validate: %v", i, err)
		}
	}

	// Spot-check the decoded tree: depth 3 and null pointers kept as nil.
	leaf := s.Layout.First.Second.Second
	if leaf.Type != LayoutTabGroup || leaf.ActiveTabID != nil || leaf.SyncGroupID != nil || len(leaf.Tabs) != 0 {
		t.Fatalf("deepest empty tab group decoded wrongly: %+v", leaf)
	}
	if s.Layout.ActiveTabID != nil || s.Layout.Tabs != nil {
		t.Fatalf("split root picked up tab-group fields: %+v", s.Layout)
	}

	got, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !bytes.Equal(got, bytes.TrimRight(want, "\n")) {
		t.Fatalf("round-trip mismatch:\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}

	// A second round-trip from the Go output is stable too.
	var s2 WorkspaceSessionState
	if err := json.Unmarshal(got, &s2); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s, s2) {
		t.Fatal("second decode differs from the first")
	}
}

func objectKeys(t *testing.T, raw []byte) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("not a JSON object: %s", raw)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestLayoutNode_MarshalEmitsOnlyVariantFields(t *testing.T) {
	t.Run("split drops tab-group fields", func(t *testing.T) {
		n := split("S", DirectionVertical, sizes(40, 60),
			tabGroup("A", nil), tabGroup("B", nil))
		n.Tabs = []WorkspaceTab{tab("x", TabKindNodeEditor)}
		n.ActiveTabID = strPtr("x")
		n.SyncGroupID = strPtr("g")

		raw, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"direction", "first", "id", "second", "sizes", "type"}
		if got := objectKeys(t, raw); !reflect.DeepEqual(got, want) {
			t.Fatalf("keys = %v, want %v (%s)", got, want, raw)
		}
	})

	t.Run("tab group drops split fields and writes nulls and []", func(t *testing.T) {
		n := LayoutNode{
			Type:      LayoutTabGroup,
			ID:        "G",
			Direction: DirectionHorizontal,
			Sizes:     sizes(50, 50),
			First:     tabGroup("A", nil),
			Second:    tabGroup("B", nil),
		}
		raw, err := json.Marshal(n)
		if err != nil {
			t.Fatal(err)
		}
		want := `{"type":"tabGroup","id":"G","tabs":[],"activeTabId":null,"syncGroupId":null}`
		if string(raw) != want {
			t.Fatalf("got %s, want %s", raw, want)
		}
	})

	t.Run("unknown type is an error", func(t *testing.T) {
		if _, err := json.Marshal(LayoutNode{Type: "grid", ID: "X"}); err == nil {
			t.Fatal("want error for unknown type")
		}
	})
}

func TestWorkspaceSessionState_MarshalDefaults(t *testing.T) {
	s := WorkspaceSessionState{
		SchemaVersion: SessionSchemaVersion,
		Layout:        *tabGroup("G", nil),
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schemaVersion":"1.0.0","layout":{"type":"tabGroup","id":"G","tabs":[],"activeTabId":null,"syncGroupId":null},"companionWindows":[]}`
	if string(raw) != want {
		t.Fatalf("got %s, want %s", raw, want)
	}
}

func TestLayoutNode_Validate(t *testing.T) {
	okGroup := func(id string) *LayoutNode {
		return tabGroup(id, strPtr(id+"-t"), tab(id+"-t", TabKindNodeEditor))
	}

	tests := []struct {
		name      string
		node      *LayoutNode
		wantPaths []string // nil => valid
	}{
		{name: "empty tab group", node: tabGroup("G", nil)},
		{name: "tab group with every kind", node: tabGroup("G", strPtr("d"),
			tab("a", TabKindNodeEditor), tab("b", TabKindPreambleForm),
			tab("c", TabKindExportProfiles), tab("d", TabKindPluginPanel))},
		{name: "split horizontal", node: split("S", DirectionHorizontal, sizes(50, 50), okGroup("A"), okGroup("B"))},
		{name: "split vertical thirds", node: split("S", DirectionVertical, sizes(33.33, 66.67), okGroup("A"), okGroup("B"))},
		{name: "sizes within tolerance", node: split("S", DirectionVertical, sizes(33.335, 66.67), okGroup("A"), okGroup("B"))},

		{name: "sizes over tolerance", node: split("S", DirectionVertical, sizes(33.34, 66.68), okGroup("A"), okGroup("B")),
			wantPaths: []string{"sizes"}},
		{name: "sizes not summing to 100", node: split("S", DirectionVertical, sizes(60, 50), okGroup("A"), okGroup("B")),
			wantPaths: []string{"sizes"}},
		{name: "sizes NaN", node: split("S", DirectionVertical, sizes(math.NaN(), 50), okGroup("A"), okGroup("B")),
			wantPaths: []string{"sizes"}},
		{name: "sizes missing", node: split("S", DirectionVertical, nil, okGroup("A"), okGroup("B")),
			wantPaths: []string{"sizes"}},
		{name: "unknown direction", node: split("S", "diagonal", sizes(50, 50), okGroup("A"), okGroup("B")),
			wantPaths: []string{"direction"}},
		{name: "empty direction", node: split("S", "", sizes(50, 50), okGroup("A"), okGroup("B")),
			wantPaths: []string{"direction"}},
		{name: "missing children", node: split("S", DirectionHorizontal, sizes(50, 50), nil, nil),
			wantPaths: []string{"first", "second"}},
		{name: "unknown tab kind", node: tabGroup("G", nil, tab("a", TabKindNodeEditor), tab("b", "terminal")),
			wantPaths: []string{"tabs[1].kind"}},
		{name: "active tab not in tabs", node: tabGroup("G", strPtr("zz"), tab("a", TabKindNodeEditor)),
			wantPaths: []string{"activeTabId"}},
		{name: "active tab in empty group", node: tabGroup("G", strPtr("a")),
			wantPaths: []string{"activeTabId"}},
		{name: "unknown node type", node: &LayoutNode{Type: "grid", ID: "X"},
			wantPaths: []string{"type"}},
		{name: "nested errors carry their path",
			node: split("R", DirectionHorizontal, sizes(50, 50),
				split("S", DirectionVertical, sizes(50, 50),
					okGroup("A"),
					tabGroup("B", strPtr("nope"), tab("b", "terminal"))),
				&LayoutNode{Type: LayoutSplit, ID: "T", Direction: DirectionVertical, Sizes: sizes(10, 10)}),
			wantPaths: []string{
				"first.second.tabs[0].kind",
				"first.second.activeTabId",
				"second.sizes",
				"second.first",
				"second.second",
			}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.node.Validate()
			if tc.wantPaths == nil {
				if err != nil {
					t.Fatalf("want valid, got %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("want errors at %v, got nil", tc.wantPaths)
			}
			if !errors.Is(err, ErrInvalidLayout) {
				t.Fatalf("errors.Is(err, ErrInvalidLayout) = false for %v", err)
			}
			var ves ValidationErrors
			if !errors.As(err, &ves) {
				t.Fatalf("want ValidationErrors, got %T", err)
			}
			got := make([]string, len(ves))
			for i, v := range ves {
				got[i] = v.Path
				if v.Message == "" || strings.HasPrefix(v.Message, " ") {
					t.Errorf("bad message for %s: %q", v.Path, v.Message)
				}
			}
			if !reflect.DeepEqual(got, tc.wantPaths) {
				t.Fatalf("paths = %v, want %v (%v)", got, tc.wantPaths, err)
			}
		})
	}
}
