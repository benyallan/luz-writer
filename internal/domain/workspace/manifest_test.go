package workspace_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

func readFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "manifest_full.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return data
}

func marshalIndent(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return append(out, '\n')
}

// decodeGeneric decodes JSON into plain Go values (numbers as json.Number)
// for semantic comparison independent of formatting.
func decodeGeneric(t *testing.T, data []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode generic: %v", err)
	}
	return v
}

func TestProjectManifest_GoldenRoundTrip_ByteEqual(t *testing.T) {
	t.Parallel()
	want := readFixture(t)

	var m workspace.ProjectManifest
	if err := json.Unmarshal(want, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	got := marshalIndent(t, m)
	if !bytes.Equal(got, want) {
		t.Fatalf("round-trip not byte-equal\n--- got ---\n%s\n--- want ---\n%s", got, want)
	}
	if !reflect.DeepEqual(decodeGeneric(t, got), decodeGeneric(t, want)) {
		t.Fatal("round-trip not semantically identical")
	}

	// Compact marshalling must be semantically identical too.
	compact, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal compact: %v", err)
	}
	if !reflect.DeepEqual(decodeGeneric(t, compact), decodeGeneric(t, want)) {
		t.Fatal("compact round-trip not semantically identical")
	}
}

func TestProjectManifest_FixtureDecodesExpectedValues(t *testing.T) {
	t.Parallel()
	var m workspace.ProjectManifest
	if err := json.Unmarshal(readFixture(t), &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if m.SchemaVersion != workspace.SchemaVersion {
		t.Errorf("schemaVersion = %q, want %q", m.SchemaVersion, workspace.SchemaVersion)
	}
	if m.EngineConfig.CustomPreambleFile != nil {
		t.Errorf("customPreambleFile = %v, want nil", *m.EngineConfig.CustomPreambleFile)
	}
	if got := m.Tree[0].Children[0].Children[0].Slug; got != "cena-1-1" {
		t.Errorf("depth-3 node slug = %q", got)
	}
	if m.Compositions[0].Mode != workspace.ModeMerged || m.Compositions[1].Mode != workspace.ModeSplitPerNode {
		t.Errorf("modes = %q, %q", m.Compositions[0].Mode, m.Compositions[1].Mode)
	}
	if m.Compositions[0].Selection.Strategy != workspace.StrategyAll ||
		m.Compositions[1].Selection.Strategy != workspace.StrategyExplicit {
		t.Errorf("strategies = %q, %q", m.Compositions[0].Selection.Strategy, m.Compositions[1].Selection.Strategy)
	}
	p0, p1 := m.ExportProfiles[0], m.ExportProfiles[1]
	if p0.TargetFormat != workspace.FormatPDF || p1.TargetFormat != workspace.FormatEPUB {
		t.Errorf("formats = %q, %q", p0.TargetFormat, p1.TargetFormat)
	}
	if p0.PreambleSource != workspace.PreambleSourcePluginPreset || p1.PreambleSource != workspace.PreambleSourceCustomFile {
		t.Errorf("preamble sources = %q, %q", p0.PreambleSource, p1.PreambleSource)
	}
	wantGeom := workspace.PageGeometry{
		TrimWidthMm: 152.4, TrimHeightMm: 228.6, BleedMm: 3.175,
		MarginTopMm: 20, MarginBottomMm: 22.5, MarginInnerMm: 22, MarginOuterMm: 16,
		MirrorMargins: true,
	}
	if p0.PageGeometry != wantGeom {
		t.Errorf("pageGeometry = %+v, want %+v", p0.PageGeometry, wantGeom)
	}
	if p0.AnnotationLayers["sources"] != "endnote" {
		t.Errorf("annotationLayers = %v", p0.AnnotationLayers)
	}
}

func TestConstants_Values(t *testing.T) {
	t.Parallel()
	cases := []struct{ got, want string }{
		{workspace.SchemaVersion, "1.0.0"},
		{workspace.ModeMerged, "merged"},
		{workspace.ModeSplitPerNode, "split_per_node"},
		{workspace.StrategyAll, "all"},
		{workspace.StrategyExplicit, "explicit"},
		{workspace.FormatPDF, "pdf"},
		{workspace.FormatEPUB, "epub"},
		{workspace.FormatTexBundle, "tex-bundle"},
		{string(workspace.PreambleSourceSolver), "solver"},
		{string(workspace.PreambleSourceCustomFile), "custom_file"},
		{string(workspace.PreambleSourcePluginPreset), "plugin_preset"},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("constant = %q, want %q", c.got, c.want)
		}
	}
}

func TestEmptySlices_SerialiseAsArrays(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		value any
		want  []string
	}{
		{
			name:  "zero manifest",
			value: workspace.ProjectManifest{},
			want:  []string{`"authors":[]`, `"tree":[]`, `"compositions":[]`, `"exportProfiles":[]`},
		},
		{
			name:  "pointer to manifest",
			value: &workspace.ProjectManifest{},
			want:  []string{`"authors":[]`, `"tree":[]`, `"compositions":[]`, `"exportProfiles":[]`},
		},
		{
			name:  "leaf node",
			value: workspace.NodeItem{ID: "n"},
			want:  []string{`"children":[]`},
		},
		{
			name: "nested leaf inside manifest tree",
			value: workspace.ProjectManifest{Tree: []workspace.NodeItem{
				{ID: "a", Children: []workspace.NodeItem{{ID: "b"}}},
			}},
			want: []string{`"id":"b","title":"","slug":"","hasContent":false,"excludeFromDefaultBuild":false,"children":[]`},
		},
		{
			name:  "selection",
			value: workspace.CompositionSelection{Strategy: workspace.StrategyAll},
			want:  []string{`"nodeIds":[]`},
		},
		{
			name:  "composition",
			value: workspace.BuildComposition{ID: "c"},
			want:  []string{`"nodeIds":[]`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := json.Marshal(tc.value)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			s := string(out)
			if strings.Contains(s, "null") && !strings.Contains(s, `"customPreambleFile":null`) {
				t.Errorf("unexpected null in %s", s)
			}
			for _, w := range tc.want {
				if !strings.Contains(s, w) {
					t.Errorf("%s missing %s", s, w)
				}
			}
		})
	}
}

func TestManifest_OptionalFieldsOmittedAndNullablePreamble(t *testing.T) {
	t.Parallel()
	out, err := json.Marshal(workspace.ProjectManifest{})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(out)
	for _, absent := range []string{`"subtitle"`, `"pluginData"`} {
		if strings.Contains(s, absent) {
			t.Errorf("%s should be omitted when empty: %s", absent, s)
		}
	}
	if !strings.Contains(s, `"customPreambleFile":null`) {
		t.Errorf("customPreambleFile should serialise as null: %s", s)
	}

	path := "preambles/main.tex"
	m := workspace.ProjectManifest{EngineConfig: workspace.EngineConfiguration{CustomPreambleFile: &path}}
	out, err = json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back workspace.ProjectManifest
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if back.EngineConfig.CustomPreambleFile == nil || *back.EngineConfig.CustomPreambleFile != path {
		t.Errorf("customPreambleFile round-trip = %v", back.EngineConfig.CustomPreambleFile)
	}
}

func TestPluginData_UnknownNamespacesSurviveEveryLocation(t *testing.T) {
	t.Parallel()
	raw := readFixture(t)
	var m workspace.ProjectManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	src := decodeGeneric(t, raw).(map[string]any)
	dst := decodeGeneric(t, out).(map[string]any)

	locations := map[string]func(map[string]any) any{
		"manifest": func(r map[string]any) any { return r["pluginData"] },
		"tree[0]": func(r map[string]any) any {
			return r["tree"].([]any)[0].(map[string]any)["pluginData"]
		},
		"tree[0].children[0]": func(r map[string]any) any {
			n := r["tree"].([]any)[0].(map[string]any)["children"].([]any)[0]
			return n.(map[string]any)["pluginData"]
		},
		"exportProfiles[0]": func(r map[string]any) any {
			return r["exportProfiles"].([]any)[0].(map[string]any)["pluginData"]
		},
	}
	for name, get := range locations {
		want, got := get(src), get(dst)
		if want == nil {
			t.Fatalf("%s: fixture has no pluginData", name)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s pluginData changed:\n got  %v\n want %v", name, got, want)
		}
	}
}

func TestPluginData_LargeIntegerAndDecimalLossless(t *testing.T) {
	t.Parallel()
	in := []byte(`{"com.example.x":{"big":9007199254740993,"neg":-12345678901234567890,"dec":0.1,"exp":1e400}}`)
	var pd workspace.PluginDataMap
	if err := json.Unmarshal(in, &pd); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := pd.Namespace("com.example.x")["big"]; got != json.Number("9007199254740993") {
		t.Errorf("big = %#v", got)
	}
	out, err := json.Marshal(pd)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"com.example.x":{"big":9007199254740993,"dec":0.1,"exp":1e400,"neg":-12345678901234567890}}`
	if string(out) != want {
		t.Errorf("got %s, want %s", out, want)
	}
}

func TestPluginData_NullAndEmpty(t *testing.T) {
	t.Parallel()
	var pd workspace.PluginDataMap
	if err := json.Unmarshal([]byte(`null`), &pd); err != nil {
		t.Fatalf("unmarshal null: %v", err)
	}
	if pd != nil {
		t.Errorf("null decoded to %v, want nil", pd)
	}
	if err := json.Unmarshal([]byte(`{"a.b":null,"c.d":{}}`), &pd); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	out, _ := json.Marshal(pd)
	if string(out) != `{"a.b":null,"c.d":{}}` {
		t.Errorf("got %s", out)
	}
	if err := json.Unmarshal([]byte(`{"a":1}`), &pd); err == nil {
		t.Error("non-object namespace should fail to decode")
	}
}

func TestPluginDataMap_Namespace(t *testing.T) {
	t.Parallel()
	pd := workspace.PluginDataMap{"com.a": {"k": "v"}}
	if got := pd.Namespace("com.a")["k"]; got != "v" {
		t.Errorf("Namespace(com.a)[k] = %v", got)
	}
	if got := pd.Namespace("com.missing"); got != nil {
		t.Errorf("missing namespace = %v, want nil", got)
	}
	var nilMap workspace.PluginDataMap
	if got := nilMap.Namespace("com.a"); got != nil {
		t.Errorf("nil map namespace = %v, want nil", got)
	}
}

func TestPluginDataMap_CloneIsDeepCopy(t *testing.T) {
	t.Parallel()
	orig := workspace.PluginDataMap{
		"com.a": {
			"obj":  map[string]any{"inner": map[string]any{"x": "1"}},
			"list": []any{"a", map[string]any{"y": "2"}, []any{"z"}},
			"num":  json.Number("3"),
			"str":  "s",
		},
		"com.nil": nil,
	}
	snapshot := marshalIndent(t, orig)

	clone := orig.Clone()
	if !reflect.DeepEqual(clone, orig) {
		t.Fatalf("clone differs:\n%v\n%v", clone, orig)
	}

	// Mutate every level of the clone.
	ns := clone.Namespace("com.a")
	ns["str"] = "changed"
	ns["new"] = true
	ns["obj"].(map[string]any)["inner"].(map[string]any)["x"] = "mutated"
	list := ns["list"].([]any)
	list[0] = "A"
	list[1].(map[string]any)["y"] = "mutated"
	list[2].([]any)[0] = "Z"
	clone["com.b"] = map[string]any{}
	delete(clone, "com.nil")

	if got := marshalIndent(t, orig); !bytes.Equal(got, snapshot) {
		t.Errorf("original mutated through clone:\n%s\nwant\n%s", got, snapshot)
	}

	if workspace.PluginDataMap(nil).Clone() != nil {
		t.Error("Clone of nil should be nil")
	}
	empty := workspace.PluginDataMap{}.Clone()
	if empty == nil || len(empty) != 0 {
		t.Errorf("Clone of empty = %#v", empty)
	}
}

func TestPluginDataMap_CloneConcurrentReaders(t *testing.T) {
	t.Parallel()
	var orig workspace.PluginDataMap
	if err := json.Unmarshal([]byte(`{"com.a":{"l":[1,{"m":[2]}]}}`), &orig); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	done := make(chan workspace.PluginDataMap)
	for range 50 {
		go func() { done <- orig.Clone() }()
	}
	for range 50 {
		c := <-done
		c.Namespace("com.a")["l"].([]any)[1].(map[string]any)["m"] = nil
	}
	if orig.Namespace("com.a")["l"].([]any)[1].(map[string]any)["m"] == nil {
		t.Error("original mutated by concurrent clones")
	}
}

// LW-115: a nil preambleOptions is written as {}, never null; set options are unchanged.
func TestEngineConfiguration_NilPreambleOptionsMarshalsAsObject(t *testing.T) {
	t.Parallel()
	got, err := json.Marshal(workspace.EngineConfiguration{DefaultEngine: "lualatex"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"defaultEngine":"lualatex","preambleOptions":{},"customPreambleFile":null}`; string(got) != want {
		t.Errorf("zero config = %s, want %s", got, want)
	}
	got, err = json.Marshal(workspace.ProjectManifest{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"engineConfig":{"defaultEngine":"","preambleOptions":{},"customPreambleFile":null}`)) {
		t.Errorf("zero manifest engineConfig: %s", got)
	}
	got, err = json.Marshal(workspace.EngineConfiguration{PreambleOptions: map[string]any{"core.tocdepth": 1}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(got, []byte(`"preambleOptions":{"core.tocdepth":1}`)) {
		t.Errorf("set options: %s", got)
	}
}

// LW-115: Clone deep-copies JSON-shaped values; any other value is documented as shared.
func TestPluginDataMap_CloneJSONShapedDeepTypedShared(t *testing.T) {
	t.Parallel()
	typed := []string{"a"}
	src := workspace.PluginDataMap{
		"x.json":  {"obj": map[string]any{"k": "v"}, "arr": []any{map[string]any{"n": json.Number("1")}}},
		"x.typed": {"s": typed},
		"x.nil":   nil,
	}
	c := src.Clone()
	c["x.json"]["obj"].(map[string]any)["k"] = "changed"
	c["x.json"]["arr"].([]any)[0].(map[string]any)["n"] = json.Number("2")
	if src["x.json"]["obj"].(map[string]any)["k"] != "v" || src["x.json"]["arr"].([]any)[0].(map[string]any)["n"] != json.Number("1") {
		t.Errorf("JSON-shaped values were shared: %v", src["x.json"])
	}
	c["x.typed"]["s"].([]string)[0] = "shared"
	if typed[0] != "shared" {
		t.Error("typed slices are documented as shared, but Clone copied it")
	}
	if ns, ok := c["x.nil"]; !ok || ns != nil {
		t.Errorf("nil namespace = %v, %v", ns, ok)
	}
}
