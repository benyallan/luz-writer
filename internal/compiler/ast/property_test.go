package ast_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
)

const propTestNodeID = "01HZX5K3M4N5P6Q7R8S9T0V1W2"

func TestCoreProperties_ExactCatalog(t *testing.T) {
	t.Parallel()
	type row struct {
		target, key, group, control string
		def                         any
		options                     []string
		visibleWhen                 *ast.VisibleWhen
	}
	want := []row{
		{"block", "role", "Structure", "select", "none", []string{"none", "chapter", "section", "subsection", "epigraph", "verse"}, nil},
		{"block", "includeInToc", "Structure", "toggle", false, nil, nil},
		{"block", "tocLevel", "Structure", "select", 1, []string{"1", "2", "3", "4"}, &ast.VisibleWhen{Key: "includeInToc", Equals: true}},
		{"block", "tocTitle", "Structure", "text", nil, nil, nil},
		{"block", "anchorId", "Links", "text", nil, nil, nil},
		{"block", "textColor", "Appearance", "color", nil, nil, nil},
		{"block", "textAlign", "Appearance", "select", "inherit", []string{"inherit", "left", "center", "right", "justify"}, nil},
		{"span", "textColor", "Appearance", "color", nil, nil, nil},
		{"span", "anchorId", "Links", "text", nil, nil, nil},
	}
	got := ast.CoreProperties()
	if len(got) != len(want) {
		t.Fatalf("CoreProperties() has %d descriptors, want %d", len(got), len(want))
	}
	for i, w := range want {
		d := got[i]
		if d.Namespace != "core" || d.Target != w.target || d.Key != w.key || d.Group != w.group || d.Control != w.control {
			t.Errorf("[%d] = %s/%s/%s group %q control %q, want core/%s/%s group %q control %q",
				i, d.Namespace, d.Target, d.Key, d.Group, d.Control, w.target, w.key, w.group, w.control)
		}
		if !reflect.DeepEqual(d.DefaultValue, w.def) {
			t.Errorf("[%d] %s.%s default = %#v, want %#v", i, w.target, w.key, d.DefaultValue, w.def)
		}
		var vals []string
		for _, o := range d.Options {
			vals = append(vals, o.Value)
		}
		if !slices.Equal(vals, w.options) {
			t.Errorf("[%d] %s.%s options = %v, want %v", i, w.target, w.key, vals, w.options)
		}
		if !reflect.DeepEqual(d.VisibleWhen, w.visibleWhen) {
			t.Errorf("[%d] %s.%s visibleWhen = %#v, want %#v", i, w.target, w.key, d.VisibleWhen, w.visibleWhen)
		}
		if d.Label == "" {
			t.Errorf("[%d] %s.%s has no label", i, w.target, w.key)
		}
		if err := ast.ValidateDescriptor(d); err != nil {
			t.Errorf("[%d] ValidateDescriptor: %v", i, err)
		}
	}
}

func TestCoreProperties_KeysMatchAttrConstants(t *testing.T) {
	t.Parallel()
	blockKeys := []string{ast.AttrRole, ast.AttrIncludeInToc, ast.AttrTocLevel, ast.AttrTocTitle,
		ast.AttrAnchorID, ast.AttrTextColor, ast.AttrTextAlign}
	spanKeys := []string{ast.AttrTextColor, ast.AttrAnchorID} // no span role (D-27)
	var gotBlock, gotSpan []string
	for _, d := range ast.CoreProperties() {
		if d.Target == ast.TargetBlock {
			gotBlock = append(gotBlock, d.Key)
		} else {
			gotSpan = append(gotSpan, d.Key)
		}
	}
	if !slices.Equal(gotBlock, blockKeys) {
		t.Errorf("block keys = %v, want %v", gotBlock, blockKeys)
	}
	if !slices.Equal(gotSpan, spanKeys) {
		t.Errorf("span keys = %v, want %v", gotSpan, spanKeys)
	}
}

// The block defaults must equal what ParseBlockAttrs applies to an attr-less node.
func TestCoreProperties_DefaultsMatchParseBlockAttrs(t *testing.T) {
	t.Parallel()
	parsed := ast.ParseBlockAttrs(ast.Node{Type: ast.NodeParagraph})
	if parsed.TocTitle != nil || parsed.AnchorID != nil || parsed.TextColor != nil {
		t.Fatalf("ParseBlockAttrs gave non-nil nullable attrs: %+v", parsed)
	}
	want := map[string]any{
		ast.AttrRole:         parsed.Role,
		ast.AttrIncludeInToc: parsed.IncludeInToc,
		ast.AttrTocLevel:     parsed.TocLevel,
		ast.AttrTextAlign:    parsed.TextAlign,
		ast.AttrTocTitle:     nil,
		ast.AttrAnchorID:     nil,
		ast.AttrTextColor:    nil,
	}
	for _, d := range ast.CoreProperties() {
		if d.Target != ast.TargetBlock {
			continue
		}
		if !reflect.DeepEqual(d.DefaultValue, want[d.Key]) {
			t.Errorf("%s default = %#v, ParseBlockAttrs gives %#v", d.Key, d.DefaultValue, want[d.Key])
		}
	}
}

// Every default and every select option of the core catalog, written into a document, must pass
// the closed-schema validator (LW-014).
func TestCoreProperties_ValuesPassValidator(t *testing.T) {
	t.Parallel()
	for _, d := range ast.CoreProperties() {
		values := []any{d.DefaultValue}
		for _, o := range d.Options {
			var v any = o.Value
			if d.Key == ast.AttrTocLevel {
				n, err := strconv.Atoi(o.Value)
				if err != nil {
					t.Fatalf("tocLevel option %q is not an integer", o.Value)
				}
				v = n
			}
			values = append(values, v)
		}
		for _, v := range values {
			doc := ast.NewEmptyDocument(propTestNodeID)
			attrs := map[string]any{d.Key: v}
			if d.Target == ast.TargetBlock {
				doc.Doc.Content[0].Attrs = attrs
			} else {
				doc.Doc.Content[0].Content = []ast.Node{{
					Type: ast.NodeText, Text: "x",
					Marks: []ast.Mark{{Type: ast.MarkSemanticSpan, Attrs: attrs}},
				}}
			}
			if err := ast.Validate(doc, nil); err != nil {
				t.Errorf("%s.%s = %#v rejected by Validate: %v", d.Target, d.Key, v, err)
			}
		}
	}
}

func TestCoreProperties_ReturnsFreshCopy(t *testing.T) {
	t.Parallel()
	a := ast.CoreProperties()
	a[0].Key = "mutated"
	a[0].Options[0].Value = "mutated"
	a[2].VisibleWhen.Equals = false
	b := ast.CoreProperties()
	if b[0].Key != ast.AttrRole || b[0].Options[0].Value != ast.RoleNone || b[2].VisibleWhen.Equals != true {
		t.Fatalf("CoreProperties shares state between calls: %+v", b[:3])
	}
}

// Golden JSON: the wire shape must match the TS PropertyDescriptor interface.
func TestPropertyDescriptor_JSONGolden(t *testing.T) {
	t.Parallel()
	byKey := map[string]ast.PropertyDescriptor{}
	for _, d := range ast.CoreProperties() {
		byKey[d.Target+"."+d.Key] = d
	}
	cases := []struct {
		name, key, golden string
	}{
		{"select with visibleWhen", "block.tocLevel",
			`{"key":"tocLevel","namespace":"core","target":"block","group":"Structure",` +
				`"label":"Table of contents level","description":"Level of the table of contents entry.",` +
				`"control":"select","defaultValue":1,"options":[{"value":"1","label":"Chapter"},` +
				`{"value":"2","label":"Section"},{"value":"3","label":"Subsection"},` +
				`{"value":"4","label":"Subsubsection"}],"visibleWhen":{"key":"includeInToc","equals":true}}`},
		{"null default, no description", "span.textColor",
			`{"key":"textColor","namespace":"core","target":"span","group":"Appearance",` +
				`"label":"Text color","control":"color","defaultValue":null}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := json.Marshal(byKey[tc.key])
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.golden {
				t.Errorf("JSON mismatch\n got: %s\nwant: %s", got, tc.golden)
			}
		})
	}
}

// Every descriptor serialises to only the TS keys, always with the required ones.
func TestPropertyDescriptor_JSONKeysMatchTS(t *testing.T) {
	t.Parallel()
	required := []string{"key", "namespace", "target", "group", "label", "control", "defaultValue"}
	optional := []string{"description", "options", "visibleWhen"}
	for _, d := range ast.CoreProperties() {
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatal(err)
		}
		for _, k := range required {
			if _, ok := m[k]; !ok {
				t.Errorf("%s.%s: missing required JSON key %q", d.Target, d.Key, k)
			}
		}
		for k := range m {
			if !slices.Contains(required, k) && !slices.Contains(optional, k) {
				t.Errorf("%s.%s: unexpected JSON key %q", d.Target, d.Key, k)
			}
		}
		var back ast.PropertyDescriptor
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		if err := ast.ValidateDescriptor(back); err != nil {
			t.Errorf("%s.%s: round-tripped descriptor invalid: %v", d.Target, d.Key, err)
		}
	}
}

func pluginDescriptor() ast.PropertyDescriptor {
	return ast.PropertyDescriptor{
		Key: "speaker", Namespace: "com.example.bible", Target: ast.TargetSpan,
		Group: "Bible", Label: "Speaker", Control: ast.ControlSelect, DefaultValue: "jesus",
		Options:     []ast.PropertyOption{{Value: "jesus", Label: "Jesus"}, {Value: "narrator", Label: "Narrator"}},
		VisibleWhen: &ast.VisibleWhen{Key: "enabled", Equals: true},
	}
}

func TestValidateDescriptor_Accepts(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*ast.PropertyDescriptor){
		"plugin select":         func(*ast.PropertyDescriptor) {},
		"two-segment namespace": func(d *ast.PropertyDescriptor) { d.Namespace = "io.luz" },
		"hyphen and digits":     func(d *ast.PropertyDescriptor) { d.Namespace = "com.my-co.plugin2" },
		"block target":          func(d *ast.PropertyDescriptor) { d.Target = ast.TargetBlock },
		"no visibleWhen":        func(d *ast.PropertyDescriptor) { d.VisibleWhen = nil },
		"core key in plugin ns": func(d *ast.PropertyDescriptor) { d.Key = ast.AttrRole },
	}
	for c, def := range map[string]any{"toggle": true, "text": "a", "color": "#A0b1C2", "number": 1.5, "anchor-picker": "sec:one", "url": "https://example.com"} {
		cases["control "+c] = func(d *ast.PropertyDescriptor) { d.Control, d.Options, d.DefaultValue = c, nil, def }
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := pluginDescriptor()
			mut(&d)
			if err := ast.ValidateDescriptor(d); err != nil {
				t.Errorf("ValidateDescriptor: %v", err)
			}
		})
	}
}

func TestValidateDescriptor_Rejects(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*ast.PropertyDescriptor){
		"empty namespace":          func(d *ast.PropertyDescriptor) { d.Namespace = "" },
		"single-segment namespace": func(d *ast.PropertyDescriptor) { d.Namespace = "bible" },
		"Core uppercase":           func(d *ast.PropertyDescriptor) { d.Namespace = "Core" },
		"empty segment":            func(d *ast.PropertyDescriptor) { d.Namespace = "com..bible" },
		"trailing dot":             func(d *ast.PropertyDescriptor) { d.Namespace = "com.bible." },
		"slash in namespace":       func(d *ast.PropertyDescriptor) { d.Namespace = "com/bible.x" },
		"space in namespace":       func(d *ast.PropertyDescriptor) { d.Namespace = "com.bi ble" },
		"uppercase namespace":      func(d *ast.PropertyDescriptor) { d.Namespace = "com.Example.bible" },
		"underscore in namespace":  func(d *ast.PropertyDescriptor) { d.Namespace = "com.example.my_plugin" },
		"core unknown key":         func(d *ast.PropertyDescriptor) { d.Namespace = "core" },
		"core span role (D-27)":    func(d *ast.PropertyDescriptor) { d.Namespace, d.Key = "core", ast.AttrRole },
		"core block-only on span":  func(d *ast.PropertyDescriptor) { d.Namespace, d.Key = "core", ast.AttrTextAlign },
		"empty key":                func(d *ast.PropertyDescriptor) { d.Key = "" },
		"key with dot":             func(d *ast.PropertyDescriptor) { d.Key = "a.b" },
		"key starts with digit":    func(d *ast.PropertyDescriptor) { d.Key = "1a" },
		"reserved pluginData key":  func(d *ast.PropertyDescriptor) { d.Key = "pluginData" },
		"bad target":               func(d *ast.PropertyDescriptor) { d.Target = "inline" },
		"empty target":             func(d *ast.PropertyDescriptor) { d.Target = "" },
		"unknown control":          func(d *ast.PropertyDescriptor) { d.Control = "slider" },
		"empty control":            func(d *ast.PropertyDescriptor) { d.Control = "" },
		"control wrong case":       func(d *ast.PropertyDescriptor) { d.Control = "Select" },
		"select without options":   func(d *ast.PropertyDescriptor) { d.Options = nil },
		"select empty options":     func(d *ast.PropertyDescriptor) { d.Options = []ast.PropertyOption{} },
		"options on toggle":        func(d *ast.PropertyDescriptor) { d.Control, d.DefaultValue = ast.ControlToggle, true },
		"empty option value": func(d *ast.PropertyDescriptor) {
			d.Options = []ast.PropertyOption{{Value: "", Label: "None"}}
		},
		"empty option label": func(d *ast.PropertyDescriptor) {
			d.Options = []ast.PropertyOption{{Value: "a", Label: " "}}
		},
		"duplicate option value": func(d *ast.PropertyDescriptor) {
			d.Options = []ast.PropertyOption{{Value: "a", Label: "A"}, {Value: "a", Label: "B"}}
		},
		"empty group":           func(d *ast.PropertyDescriptor) { d.Group = "" },
		"blank label":           func(d *ast.PropertyDescriptor) { d.Label = "  " },
		"visibleWhen empty key": func(d *ast.PropertyDescriptor) { d.VisibleWhen = &ast.VisibleWhen{} },
		"visibleWhen self":      func(d *ast.PropertyDescriptor) { d.VisibleWhen = &ast.VisibleWhen{Key: d.Key} },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := pluginDescriptor()
			mut(&d)
			err := ast.ValidateDescriptor(d)
			if !errors.Is(err, ast.ErrInvalidDescriptor) {
				t.Errorf("ValidateDescriptor(%+v) = %v, want ErrInvalidDescriptor", d, err)
			}
		})
	}
}
