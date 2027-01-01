package plugins_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/plugins"
)

func prop(ns, key, visibleWhen string) ast.PropertyDescriptor {
	d := ast.PropertyDescriptor{Key: key, Namespace: ns, Target: ast.TargetBlock, Group: "G", Label: "L", Control: ast.ControlToggle, DefaultValue: false}
	if visibleWhen != "" {
		d.VisibleWhen = &ast.VisibleWhen{Key: visibleWhen, Equals: true}
	}
	return d
}

func option(ns, name string, weight int) solver.PreambleOption {
	return solver.PreambleOption{ID: ns + "." + name, Namespace: ns, Category: "c", Label: "L", Control: solver.ControlToggle,
		DefaultValue: false, Weight: weight, EmitByEngine: map[string]string{"*": `\relax`}}
}

func contributing(id string) plugins.PluginManifest {
	return plugins.PluginManifest{ID: id, Contributes: plugins.Contributions{
		StructuralRoles: []string{id + ".psalm", id + ".hymn"},
		PropertySchemas: []ast.PropertyDescriptor{prop(id, "b", "a"), prop(id, "a", "")},
		PreambleOptions: []solver.PreambleOption{option(id, "z", 500), option(id, "y", 500)},
	}}
}

func keys(ds []ast.PropertyDescriptor) []string {
	var out []string
	for _, d := range ds {
		out = append(out, d.Namespace+"/"+d.Target+"/"+d.Key)
	}
	return out
}

func optionIDs(os []solver.PreambleOption) []string {
	var out []string
	for _, o := range os {
		out = append(out, o.ID)
	}
	return out
}

func TestCollectContributions_OrderDoesNotMatter(t *testing.T) {
	a, b, c := contributing("org.a"), contributing("org.b"), contributing("org.c")
	c.Contributes.StructuralRoles = []string{"core.x"} // an error must not depend on the order either
	a.Contributes.PreambleOptions[0].Weight = 0
	dup := contributing("org.d")
	other := dup
	other.Contributes.StructuralRoles = nil

	core := slices.Concat(solver.CoreOptionsA(), solver.CoreOptionsB())
	type result struct{ set, errs, catalog, schema string }
	run := func(ms ...plugins.PluginManifest) result {
		t.Helper()
		cs, errs := plugins.CollectContributions(ms)
		cat, err := plugins.BuildCatalog(core, cs)
		if err != nil {
			t.Fatal(err)
		}
		return result{fmt.Sprint(cs.Roles, keys(cs.Properties), optionIDs(cs.PreambleOptions)), fmt.Sprint(errs),
			fmt.Sprint(optionIDs(cat.All())), fmt.Sprint(keys(plugins.InspectorSchema(ast.CoreProperties(), cs)))}
	}
	want := run(a, b, c, dup, other)
	if w := "[org.a.psalm org.a.hymn org.b.psalm org.b.hymn] [org.a/block/b org.a/block/a org.b/block/b org.b/block/a org.c/block/b org.c/block/a]" +
		" [org.a.y org.b.z org.b.y org.c.z org.c.y]"; want.set != w {
		t.Errorf("set = %s\nwant  %s", want.set, w)
	}
	for _, ms := range [][]plugins.PluginManifest{{other, dup, c, b, a}, {b, dup, a, other, c}} {
		if got := run(ms...); got != want {
			t.Errorf("got  %+v\nwant %+v", got, want)
		}
	}
}

func TestCollectContributions_LeavesOutWhatIsInvalid(t *testing.T) {
	const id = "org.a"
	span := prop(id, "s", "a") // "a" exists for blocks only
	span.Target = ast.TargetSpan
	noLabel := prop(id, "n", "")
	noLabel.Label = ""
	weight := option(id, "w", 5)

	for name, tc := range map[string]struct {
		c    plugins.Contributions
		want []string // one text per error, in order
		keep string
	}{
		"roles": {plugins.Contributions{StructuralRoles: []string{"chapter", "org.b.x", id + ":x", id + ".X", id + ".x.y", id + ".ok", id + ".ok"}},
			[]string{`"chapter"`, `"org.b.x"`, `"org.a:x"`, `"org.a.X"`, `"org.a.x.y"`, "twice"}, "[org.a.ok] [] []"},
		"properties": {plugins.Contributions{PropertySchemas: []ast.PropertyDescriptor{prop("core", "role", ""), prop("org.b", "a", ""), noLabel, prop(id, "a", ""), prop(id, "a", ""), span}},
			[]string{`namespace "core"`, `namespace "org.b"`, "label is empty", "twice", "no span property"}, "[] [org.a/block/a] []"},
		"visibleWhen in a chain": {plugins.Contributions{PropertySchemas: []ast.PropertyDescriptor{prop(id, "c", "b"), prop(id, "b", "a"), prop(id, "a", "gone"), prop(id, "x", "")}},
			[]string{`"a": visibleWhen names "gone"`, `"b": visibleWhen names "a"`, `"c": visibleWhen names "b"`}, "[] [org.a/block/x] []"},
		"options": {plugins.Contributions{PreambleOptions: []solver.PreambleOption{option("core", "x", 500), option("org.b", "x", 500), weight, option(id, "x", 500), option(id, "x", 600)}},
			[]string{`namespace "core"`, `namespace "org.b"`, "weight", "twice"}, "[] [] [org.a.x]"},
	} {
		t.Run(name, func(t *testing.T) {
			cs, errs := plugins.CollectContributions([]plugins.PluginManifest{{ID: id, Contributes: tc.c}, {ID: "org.z"}})
			if got := fmt.Sprint(cs.Roles, keys(cs.Properties), optionIDs(cs.PreambleOptions)); got != tc.keep {
				t.Errorf("kept %s, want %s", got, tc.keep)
			}
			if len(errs) != len(tc.want) {
				t.Fatalf("%d errors, want %d: %v", len(errs), len(tc.want), errs)
			}
			for i, err := range errs {
				if !errors.Is(err, plugins.ErrInvalidContribution) || !strings.Contains(err.Error(), tc.want[i]) || !strings.Contains(err.Error(), id) {
					t.Errorf("error %d = %v, want %q", i, err, tc.want[i])
				}
			}
		})
	}
}

func TestCollectContributions_Plugins(t *testing.T) {
	cs, errs := plugins.CollectContributions([]plugins.PluginManifest{contributing("core"), contributing("org.a"), contributing("Org.B"), contributing("org.a")})
	if len(errs) != 3 || !reflect.DeepEqual(cs, plugins.ContributionSet{}) {
		t.Errorf("errs = %v, set = %+v", errs, cs)
	}
	if cs, errs := plugins.CollectContributions(nil); errs != nil || !reflect.DeepEqual(cs, plugins.ContributionSet{}) {
		t.Errorf("no plugin: %+v, %v", cs, errs)
	}
}

func TestBuildCatalog_Duplicates(t *testing.T) {
	o := option("org.a", "x", 500)
	if _, err := plugins.BuildCatalog([]solver.PreambleOption{o}, plugins.ContributionSet{PreambleOptions: []solver.PreambleOption{o}}); !errors.Is(err, solver.ErrDuplicateOption) {
		t.Errorf("err = %v", err)
	}
	if _, err := plugins.BuildCatalog([]solver.PreambleOption{o, o}, plugins.ContributionSet{}); !errors.Is(err, solver.ErrDuplicateOption) {
		t.Errorf("core: err = %v", err)
	}
}

func TestInspectorSchema(t *testing.T) {
	core := ast.CoreProperties()
	if got := plugins.InspectorSchema(core, plugins.ContributionSet{}); !reflect.DeepEqual(got, core) {
		t.Errorf("without plugins: %+v", got)
	}

	cs, errs := plugins.CollectContributions([]plugins.PluginManifest{contributing("org.b"), contributing("org.a")})
	if errs != nil {
		t.Fatal(errs)
	}
	got := plugins.InspectorSchema(core, cs)
	if !reflect.DeepEqual(core, ast.CoreProperties()) {
		t.Error("core was changed")
	}
	want := slices.Concat(keys(core), []string{"core/span/role", "org.a/block/b", "org.a/block/a", "org.b/block/b", "org.b/block/a"})
	if !slices.Equal(keys(got), want) {
		t.Errorf("order = %v\nwant    %v", keys(got), want)
	}
	fromPlugins := []ast.PropertyOption{{Value: "org.a.psalm", Label: "psalm (org.a)"}, {Value: "org.a.hymn", Label: "hymn (org.a)"},
		{Value: "org.b.psalm", Label: "psalm (org.b)"}, {Value: "org.b.hymn", Label: "hymn (org.b)"}}
	if block := got[0]; !slices.Equal(block.Options, slices.Concat(core[0].Options, fromPlugins)) {
		t.Errorf("block roles = %v", block.Options)
	}
	if span := got[len(core)]; !slices.Equal(span.Options, fromPlugins) || span.DefaultValue != nil || span.Control != ast.ControlSelect {
		t.Errorf("span role = %+v", span)
	}
}

func TestRoleCatalog(t *testing.T) {
	r := plugins.RoleCatalog{}
	for role, want := range map[string][2]bool{
		"org.a.psalm": {true, true}, "com.example.cover-studio.epigraph": {true, true}, // of any plugin, active or not
		"chapter": {true, false}, "none": {true, false},
		"": {}, "psalm": {}, "org.psalm": {}, "core.psalm": {}, "org.a.": {}, ".org.a": {}, "org.a.Psalm": {}, "org.a:psalm": {}, "org..psalm": {}, "org.a.b c": {},
	} {
		if got := [2]bool{r.IsBlockRole(role), r.IsSpanRole(role)}; got != want {
			t.Errorf("%q: block and span = %v, want %v", role, got, want)
		}
	}
}
