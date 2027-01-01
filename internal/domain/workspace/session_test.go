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
	"strconv"
	"strings"
	"testing"
	"time"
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

// The frontend writes this session: a main window and a detached one that gave the same ids to their
// groups and tabs (CompanionApp.spec.ts compares it). The prefix of the detached one keeps them apart.
func TestSessionState_CompanionFixtureIsValid(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "session_companion.json"))
	if err != nil {
		t.Fatal(err)
	}
	decode := func(data []byte) (s WorkspaceSessionState) {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := decode(data)
	if len(s.CompanionWindows) != 1 || s.Layout.Type != LayoutSplit || s.CompanionWindows[0].Layout.Type != LayoutSplit {
		t.Fatalf("want a split in both windows: %s", data)
	}
	if err := s.Validate(); err != nil {
		t.Error(err)
	}
	prefix := []byte(s.CompanionWindows[0].WindowID + ":")
	if err := decode(bytes.ReplaceAll(data, prefix, nil)).Validate(); !errors.Is(err, ErrInvalidSession) {
		t.Errorf("without the prefix: %v, want the ids refused", err)
	}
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

// LW-192: a valid session, mutated once per invariant, must fail at the given path.
func TestWorkspaceSessionState_ValidateRejectsEachInvariant(t *testing.T) {
	t.Parallel()
	valid := func() WorkspaceSessionState {
		return WorkspaceSessionState{
			SchemaVersion: SessionSchemaVersion,
			Layout: *split("S", DirectionHorizontal, sizes(50, 50),
				tabGroup("A", strPtr("a1"), tab("a1", TabKindNodeEditor)),
				tabGroup("B", nil)),
			CompanionWindows: []CompanionWindowState{{
				WindowID: "W",
				Layout:   *tabGroup("C", strPtr("c1"), tab("c1", TabKindPreambleForm)),
				Geometry: WindowGeometry{Width: 800, Height: 600},
			}},
		}
	}
	if err := valid().Validate(); err != nil {
		t.Fatalf("base session: %v", err)
	}

	deep := func(levels int) LayoutNode {
		n := tabGroup("leaf", nil)
		for i := range levels - 1 {
			id := "s" + strings.Repeat("x", i)
			n = split(id, DirectionVertical, sizes(50, 50), n, tabGroup("g"+id, nil))
		}
		return *n
	}

	cases := []struct {
		name  string
		edit  func(*WorkspaceSessionState)
		path  string
		cause error
	}{
		{"empty schemaVersion", func(s *WorkspaceSessionState) { s.SchemaVersion = "" }, "schemaVersion", ErrInvalidSession},
		{"future schemaVersion", func(s *WorkspaceSessionState) { s.SchemaVersion = "2.0.0" }, "schemaVersion", ErrInvalidSession},
		{"unknown theme", func(s *WorkspaceSessionState) { s.Theme = "blue" }, "theme", ErrInvalidSession},
		{"negative size", func(s *WorkspaceSessionState) { s.Layout.Sizes = sizes(150, -50) }, "layout.sizes", ErrInvalidLayout},
		{"infinite size", func(s *WorkspaceSessionState) { s.Layout.Sizes = sizes(math.Inf(1), 50) }, "layout.sizes", ErrInvalidLayout},
		{"NaN size", func(s *WorkspaceSessionState) { s.Layout.Sizes = sizes(math.NaN(), 50) }, "layout.sizes", ErrInvalidLayout},
		{"empty node id", func(s *WorkspaceSessionState) { s.Layout.First.ID = "" }, "layout.first.id", ErrInvalidLayout},
		{"empty tab id", func(s *WorkspaceSessionState) { s.Layout.First.Tabs[0].ID = ""; s.Layout.First.ActiveTabID = nil }, "layout.first.tabs[0].id", ErrInvalidLayout},
		{"node id repeated in one tree", func(s *WorkspaceSessionState) { s.Layout.Second.ID = "A" }, "layout.second.id", ErrInvalidSession},
		{"tab id equal to a node id", func(s *WorkspaceSessionState) {
			s.Layout.First.Tabs[0].ID = "B"
			s.Layout.First.ActiveTabID = strPtr("B")
		}, "layout.second.id", ErrInvalidSession},
		{"id repeated across windows", func(s *WorkspaceSessionState) { s.CompanionWindows[0].Layout.ID = "A" }, "companionWindows[0].layout.id", ErrInvalidSession},
		{"window id equal to a node id", func(s *WorkspaceSessionState) { s.CompanionWindows[0].WindowID = "S" }, "companionWindows[0].windowId", ErrInvalidSession},
		{"window ids repeated", func(s *WorkspaceSessionState) {
			w := s.CompanionWindows[0]
			w.Layout = *tabGroup("D", nil)
			s.CompanionWindows = append(s.CompanionWindows, w)
		}, "companionWindows[1].windowId", ErrInvalidSession},
		{"empty window id", func(s *WorkspaceSessionState) { s.CompanionWindows[0].WindowID = " " }, "companionWindows[0].windowId", ErrInvalidSession},
		{"zero width", func(s *WorkspaceSessionState) { s.CompanionWindows[0].Geometry.Width = 0 }, "companionWindows[0].geometry.width", ErrInvalidSession},
		{"negative height", func(s *WorkspaceSessionState) { s.CompanionWindows[0].Geometry.Height = -1 }, "companionWindows[0].geometry.height", ErrInvalidSession},
		{"companion layout invalid", func(s *WorkspaceSessionState) { s.CompanionWindows[0].Layout.Tabs[0].Kind = "x" }, "companionWindows[0].layout.tabs[0].kind", ErrInvalidLayout},
		{"too deep", func(s *WorkspaceSessionState) { s.Layout = deep(MaxLayoutDepth + 1) }, "layout" + strings.Repeat(".first", MaxLayoutDepth), ErrInvalidLayout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := valid()
			tc.edit(&s)
			err := s.Validate()
			var verrs ValidationErrors
			if !errors.As(err, &verrs) {
				t.Fatalf("err = %v, want ValidationErrors", err)
			}
			for _, ve := range verrs {
				if ve.Path == tc.path {
					if !errors.Is(ve, tc.cause) {
						t.Errorf("%s: cause = %v, want %v", ve.Path, ve.Unwrap(), tc.cause)
					}
					return
				}
			}
			t.Fatalf("no problem at %q in %v", tc.path, err)
		})
	}

	t.Run("deepest allowed tree is valid", func(t *testing.T) {
		t.Parallel()
		s := valid()
		s.Layout = deep(MaxLayoutDepth)
		if err := s.Validate(); err != nil {
			t.Fatalf("depth %d: %v", MaxLayoutDepth, err)
		}
	})
}

// LW-192: LayoutNode decodes strictly. A refused node does not fail decoding (a bridge call
// must still reach its method); Validate reports it at the node's path, wrapping ErrInvalidLayout.
func TestLayoutNode_StrictDecodingIsReportedByValidate(t *testing.T) {
	t.Parallel()
	const g = `{"type":"tabGroup","id":"g","tabs":[],"activeTabId":null,"syncGroupId":null}`
	const g2 = `{"type":"tabGroup","id":"h","tabs":[],"activeTabId":null,"syncGroupId":null}`
	splitWith := func(extra string) string {
		return `{"type":"split","id":"s","direction":"horizontal","sizes":[50,50],"first":` + g + `,"second":` + g2 + extra + `}`
	}
	cases := []struct {
		name, raw, path string
	}{
		{"unknown type", `{"type":"grid","id":"x"}`, "layout.type"},
		{"missing type", `{"id":"x"}`, "layout.type"},
		{"type not a string", `{"type":1,"id":"x"}`, "layout.type"},
		{"split with tabs", splitWith(`,"tabs":[]`), "layout.tabs"},
		{"tab group with sizes", `{"type":"tabGroup","id":"g","tabs":[],"activeTabId":null,"syncGroupId":null,"sizes":[50,50]}`, "layout.sizes"},
		{"unknown field", `{"type":"tabGroup","id":"g","tabs":[],"activeTabId":null,"syncGroupId":null,"color":"red"}`, "layout.color"},
		{"three sizes", `{"type":"split","id":"s","direction":"horizontal","sizes":[50,50,7],"first":` + g + `,"second":` + g2 + `}`, "layout.sizes"},
		{"one size", `{"type":"split","id":"s","direction":"horizontal","sizes":[100],"first":` + g + `,"second":` + g2 + `}`, "layout.sizes"},
		{"sizes not numbers", `{"type":"split","id":"s","direction":"horizontal","sizes":["a","b"],"first":` + g + `,"second":` + g2 + `}`, "layout.sizes"},
		{"bad nested child", `{"type":"split","id":"s","direction":"horizontal","sizes":[50,50],"first":` + g + `,"second":{"type":"?","id":"q"}}`, "layout.second.type"},
		{"unknown field in tab", `{"type":"tabGroup","id":"g","tabs":[{"id":"t","kind":"node-editor","targetId":"","title":"","pinned":false,"x":1}],"activeTabId":null,"syncGroupId":null}`, "layout"},
		{"not an object", `[1,2]`, "layout"},
		{"id of the wrong JSON type", `{"type":"tabGroup","id":7,"tabs":[],"activeTabId":null,"syncGroupId":null}`, "layout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var s WorkspaceSessionState
			raw := `{"schemaVersion":"1.0.0","layout":` + tc.raw + `,"companionWindows":[]}`
			if err := json.Unmarshal([]byte(raw), &s); err != nil {
				t.Fatalf("decoding must not fail: %v", err)
			}
			err := s.Validate()
			var verrs ValidationErrors
			if !errors.As(err, &verrs) {
				t.Fatalf("err = %v, want ValidationErrors", err)
			}
			for _, ve := range verrs {
				if ve.Path == tc.path {
					if !errors.Is(ve, ErrInvalidLayout) {
						t.Errorf("%s does not wrap ErrInvalidLayout", ve.Path)
					}
					return
				}
			}
			t.Fatalf("no problem at %q in %v", tc.path, err)
		})
	}

	t.Run("refused node keeps nothing of its variant", func(t *testing.T) {
		t.Parallel()
		var n LayoutNode
		if err := json.Unmarshal([]byte(`{"type":"split","id":"s","direction":"horizontal","sizes":[50,50,7],"first":`+g+`,"second":`+g2+`}`), &n); err != nil {
			t.Fatal(err)
		}
		if n.Type != LayoutSplit || n.ID != "s" || n.Sizes != nil || n.First != nil || n.Second != nil {
			t.Fatalf("refused node = %+v, want type and id only", n)
		}
	})

	t.Run("null is a no-op", func(t *testing.T) {
		t.Parallel()
		n := LayoutNode{ID: "keep"}
		if err := json.Unmarshal([]byte(`null`), &n); err != nil || n.ID != "keep" {
			t.Fatalf("null: %v %+v", err, n)
		}
	})
}

// LW-192: a tree shaped like the frontend's layout ops produce (ids from defaultLayoutIdGenerator,
// a split with null-free children, an empty group) decodes, validates and re-encodes unchanged.
func TestLayoutNode_FrontendShapedTreeRoundTrips(t *testing.T) {
	t.Parallel()
	const raw = `{"schemaVersion":"1.0.0","layout":{"type":"split","id":"split-1","direction":"horizontal","sizes":[28.29,71.71],"first":{"type":"tabGroup","id":"tabGroup-1","tabs":[{"id":"tab-1","kind":"export-profiles","targetId":"t-a","title":"Tab a","pinned":true}],"activeTabId":"tab-1","syncGroupId":null},"second":{"type":"split","id":"split-2","direction":"vertical","sizes":[50,50],"first":{"type":"tabGroup","id":"tabGroup-2","tabs":[],"activeTabId":null,"syncGroupId":"sync-1"},"second":{"type":"tabGroup","id":"tabGroup-3","tabs":[{"id":"tab-2","kind":"node-editor","targetId":"n1","title":"N","pinned":false}],"activeTabId":"tab-2","syncGroupId":null}}},"companionWindows":[]}`
	var s WorkspaceSessionState
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != raw {
		t.Fatalf("round trip changed the JSON:\n got %s\nwant %s", out, raw)
	}
}

// LW-192 review: a crafted, very deep layout file decodes in linear time (it is not walked past
// MaxLayoutDepth) and Validate reports the depth problem.
func TestLayoutNode_DeepFileDecodesFastAndIsRejected(t *testing.T) {
	t.Parallel()
	const levels = 9000 // near encoding/json's own nesting limit
	const leaf = `{"type":"tabGroup","id":"leaf","tabs":[],"activeTabId":null,"syncGroupId":null}`
	var b strings.Builder
	b.WriteString(`{"schemaVersion":"1.0.0","layout":`)
	for i := range levels {
		b.WriteString(`{"type":"split","id":"s` + strconv.Itoa(i) + `","direction":"vertical","sizes":[50,50],"second":` + leaf + `,"first":`)
	}
	b.WriteString(leaf)
	b.WriteString(strings.Repeat("}", levels))
	b.WriteString(`,"companionWindows":[]}`)

	start := time.Now()
	var s WorkspaceSessionState
	if err := json.Unmarshal([]byte(b.String()), &s); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("decoding %d levels took %v: not linear", levels, d)
	}
	err := s.Validate()
	if err == nil || !errors.Is(err, ErrInvalidLayout) || !strings.Contains(err.Error(), "deeper than") {
		t.Fatalf("Validate = %v, want a depth problem", err)
	}
}

func TestJSONNesting(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]int{
		`1`:                      0,
		`{}`:                     1,
		`{"a":[{"b":[]}]}`:       4,
		`{"s":"[[[{{{"}`:         1,
		`{"s":"\\\"[[[","t":[]}`: 2,
	} {
		if got := jsonNesting([]byte(raw)); got != want {
			t.Errorf("jsonNesting(%s) = %d, want %d", raw, got, want)
		}
	}
}
