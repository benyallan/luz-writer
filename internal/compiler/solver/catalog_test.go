package solver_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
)

// opt returns a minimal valid toggle option with the given ID and weight.
func opt(ns, name string, weight int) solver.PreambleOption {
	return solver.PreambleOption{
		ID:           ns + "." + name,
		Namespace:    ns,
		Category:     "test",
		Label:        name,
		Control:      solver.ControlToggle,
		DefaultValue: false,
		Weight:       weight,
		EmitByEngine: map[string]string{solver.EmitFallbackEngine: `\usepackage{` + name + `}`},
	}
}

func ids(opts []solver.PreambleOption) []string {
	out := make([]string, len(opts))
	for i, o := range opts {
		out[i] = o.ID
	}
	return out
}

func TestPreambleOption_JSONTags_MatchContract(t *testing.T) {
	t.Parallel()
	o := solver.PreambleOption{
		ID: "core.x", Namespace: "core", Category: "c", Label: "l", Description: "d",
		Control: solver.ControlSelect, DefaultValue: "a",
		Choices:              []solver.OptionChoice{{Value: "a", Label: "A"}},
		Hidden:               true,
		RequiredCapabilities: []string{"opentype_fonts"},
		ExcludedEngines:      []string{"pdflatex"},
		EngineNotes:          map[string]string{"pdflatex": "n"},
		Weight:               100,
		Requires:             []string{"core.r"}, ConflictsWith: []string{"core.c"},
		Before: []string{"core.b"}, After: []string{"core.a"},
		EmitByEngine: map[string]string{"*": "e"},
	}
	b, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	want := []string{"id", "namespace", "category", "label", "description", "control", "defaultValue",
		"choices", "hidden", "requiredCapabilities", "excludedEngines", "engineNotes", "weight",
		"requires", "conflictsWith", "before", "after", "emitByEngine"}
	for _, k := range want {
		if _, ok := got[k]; !ok {
			t.Errorf("missing JSON key %q", k)
		}
	}
	if len(got) != len(want) {
		t.Errorf("got %d keys, want %d: %v", len(got), len(want), got)
	}
	if c := got["choices"].([]any)[0].(map[string]any); c["value"] != "a" || c["label"] != "A" {
		t.Errorf("choice JSON = %v", c)
	}

	// omitempty fields vanish; required ones stay.
	b, _ = json.Marshal(opt("core", "min", 100))
	var minimal map[string]any
	_ = json.Unmarshal(b, &minimal)
	for _, k := range []string{"description", "choices", "hidden", "requiredCapabilities", "excludedEngines",
		"engineNotes", "requires", "conflictsWith", "before", "after"} {
		if _, ok := minimal[k]; ok {
			t.Errorf("empty %q should be omitted", k)
		}
	}
	for _, k := range []string{"defaultValue", "weight", "emitByEngine", "control"} {
		if _, ok := minimal[k]; !ok {
			t.Errorf("%q must always be present", k)
		}
	}
}

func TestValidateOption(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(*solver.PreambleOption)
		valid  bool
	}{
		{"valid toggle", func(*solver.PreambleOption) {}, true},
		{"plugin reverse-DNS namespace", func(o *solver.PreambleOption) {
			o.Namespace, o.ID = "com.example.plug", "com.example.plug.opt"
		}, true},
		{"weight lower bound 100", func(o *solver.PreambleOption) { o.Weight = 100 }, true},
		{"weight upper bound 999", func(o *solver.PreambleOption) { o.Weight = 999 }, true},
		{"select with a choice", func(o *solver.PreambleOption) {
			o.Control = solver.ControlSelect
			o.Choices = []solver.OptionChoice{{Value: "book", Label: "Book"}}
			o.DefaultValue = "book"
		}, true},
		{"all six capabilities", func(o *solver.PreambleOption) {
			for _, c := range engines.AllCapabilities() {
				o.RequiredCapabilities = append(o.RequiredCapabilities, string(c))
			}
		}, true},
		{"every control kind", func(o *solver.PreambleOption) { o.Control = solver.ControlFontPicker }, true},

		{"weight 50", func(o *solver.PreambleOption) { o.Weight = 50 }, false},
		{"weight 99", func(o *solver.PreambleOption) { o.Weight = 99 }, false},
		{"weight 1000", func(o *solver.PreambleOption) { o.Weight = 1000 }, false},
		{"bad control", func(o *solver.PreambleOption) { o.Control = "slider" }, false},
		{"empty control", func(o *solver.PreambleOption) { o.Control = "" }, false},
		{"select without choices", func(o *solver.PreambleOption) { o.Control = solver.ControlSelect }, false},
		{"unknown capability", func(o *solver.PreambleOption) { o.RequiredCapabilities = []string{"quantum"} }, false},
		{"nil emitByEngine", func(o *solver.PreambleOption) { o.EmitByEngine = nil }, false},
		{"empty emitByEngine", func(o *solver.PreambleOption) { o.EmitByEngine = map[string]string{} }, false},
		{"empty namespace", func(o *solver.PreambleOption) { o.Namespace = "" }, false},
		{"id without name", func(o *solver.PreambleOption) { o.ID = "core." }, false},
		{"id without namespace", func(o *solver.PreambleOption) { o.ID = "geometry" }, false},
		{"id prefix mismatch", func(o *solver.PreambleOption) { o.ID = "plug.geometry" }, false},
		{"id prefix only partly matches", func(o *solver.PreambleOption) { o.ID = "corex.geometry" }, false},
		{"name with extra dot", func(o *solver.PreambleOption) { o.ID = "core.a.b" }, false},
		{"name with space", func(o *solver.PreambleOption) { o.ID = "core.a b" }, false},
		{"namespace of one segment that is not core", func(o *solver.PreambleOption) { o.Namespace, o.ID = "bible", "bible.opt" }, false},
		{"namespace in uppercase", func(o *solver.PreambleOption) { o.Namespace, o.ID = "com.Example", "com.Example.opt" }, false},
		{"namespace with an underscore", func(o *solver.PreambleOption) { o.Namespace, o.ID = "com.my_plug", "com.my_plug.opt" }, false},
		{"name in uppercase", func(o *solver.PreambleOption) { o.ID = "core.Geometry" }, false},
		{"name with an underscore and a hyphen", func(o *solver.PreambleOption) { o.ID = "core.a_b-c1" }, true},
		{"namespace empty segment", func(o *solver.PreambleOption) { o.Namespace, o.ID = "com..x", "com..x.opt" }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := opt("core", "geometry", 150)
			tc.mutate(&o)
			err := solver.ValidateOption(o)
			if tc.valid && err != nil {
				t.Fatalf("want valid, got %v", err)
			}
			if !tc.valid && !errors.Is(err, solver.ErrInvalidOption) {
				t.Fatalf("want ErrInvalidOption, got %v", err)
			}
		})
	}
}

// LW-130: a select has distinct choice values, and its default is one of them.
func TestValidateOption_SelectChoices(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		def     any
		choices []string
		want    string // in the error; "" when valid
	}{
		{"default among the choices", "b", []string{"a", "b"}, ""},
		{"no default", nil, []string{"a", "b"}, ""},
		{"empty value as a choice and default", "", []string{"", "b"}, ""},
		{"repeated value", "a", []string{"a", "b", "a"}, `choice value "a" is repeated`},
		{"default not a choice", "z", []string{"a", "b"}, `default value "z" is not one`},
		{"empty default not a choice", "", []string{"a"}, `default value "" is not one`},
		// The solver takes a number for the choice of its decimal string (D-26).
		{"number for a choice written as text", 2, []string{"1", "2"}, ""},
		{"JSON number for a choice written as text", 1.5, []string{"1", "1.5"}, ""},
		{"number not a choice", 3, []string{"1", "2"}, "default value 3 is not one"},
		{"bool for a choice written as text", false, []string{"false"}, "default value false is not one"},
	} {
		o := opt("core", "class", 100)
		o.Control, o.DefaultValue = solver.ControlSelect, tc.def
		for _, v := range tc.choices {
			o.Choices = append(o.Choices, solver.OptionChoice{Value: v, Label: "same label"})
		}
		wantOptionError(t, tc.name, o, tc.want)
	}
	// Choices mean nothing to the other controls.
	o := opt("core", "class", 100)
	o.Choices = []solver.OptionChoice{{Value: "a"}, {Value: "a"}}
	wantOptionError(t, "toggle with choices", o, "")
}

// LW-134: a default that could be changed through a copy of the option is refused.
func TestValidateOption_ScalarDefault(t *testing.T) {
	t.Parallel()
	for _, v := range []any{nil, true, "a", 1, int8(1), int16(1), int32(1), int64(1), uint(1), uint8(1), uint16(1),
		uint32(1), uint64(1), float32(1.5), 1.5, json.Number("1.5")} {
		o := opt("core", "x", 100)
		o.DefaultValue = v
		wantOptionError(t, fmt.Sprintf("%T", v), o, "")
	}
	for _, v := range []any{[]string{"a"}, []any{}, map[string]any{"a": 1}, struct{ A int }{1}, new(int), [1]int{1}} {
		// A select compares the default with its choices: a slice must not panic there.
		for _, control := range []string{solver.ControlText, solver.ControlSelect} {
			o := opt("core", "x", 100)
			o.Control, o.DefaultValue, o.Choices = control, v, []solver.OptionChoice{{Value: "a"}}
			wantOptionError(t, fmt.Sprintf("%T for %s", v, control), o, "is not a scalar")
		}
	}
}

// LW-137: a relation names an option once, and never the option itself.
func TestValidateOption_Relations(t *testing.T) {
	t.Parallel()
	lists := map[string]func(*solver.PreambleOption) *[]string{
		"requires":      func(o *solver.PreambleOption) *[]string { return &o.Requires },
		"conflictsWith": func(o *solver.PreambleOption) *[]string { return &o.ConflictsWith },
		"before":        func(o *solver.PreambleOption) *[]string { return &o.Before },
		"after":         func(o *solver.PreambleOption) *[]string { return &o.After },
	}
	all := opt("core", "x", 100)
	for name, list := range lists {
		*list(&all) = []string{"core.a", "core.b"}
		o := opt("core", "x", 100)
		*list(&o) = []string{"core.a", "core.b", "core.a"}
		wantOptionError(t, name+" repeated", o, name+` names "core.a" twice`)
		*list(&o) = []string{"core.a", "core.x"}
		wantOptionError(t, name+" itself", o, name+` names the option itself, "core.x"`)
	}
	wantOptionError(t, "the same option in different lists", all, "")
}

// LW-147, D-33: every template parses, and renders for the default and for every choice.
func TestValidateOption_Templates(t *testing.T) {
	t.Parallel()
	const value = `\x{ {{- .Value -}} }`
	for _, tc := range []struct {
		name    string
		control string
		def     any
		choices []string
		emit    map[string]string
		want    string // in the error; "" when valid
	}{
		{"renders", solver.ControlToggle, false, nil, map[string]string{"*": value}, ""},
		{"no template marks", solver.ControlDimension, "wide", nil, map[string]string{"*": `\x{}}`}, ""},
		{"does not parse", solver.ControlToggle, false, nil, map[string]string{"*": `{{.Value`}, `emitByEngine["*"]`},
		{"unknown function", solver.ControlToggle, false, nil, map[string]string{"*": `{{upper .Value}}`}, `"upper" not defined`},
		{"unknown field", solver.ControlToggle, false, nil, map[string]string{"*": `{{.Nope}}`}, "Nope"},
		{"one engine only", solver.ControlToggle, false, nil, map[string]string{"*": value, "lualatex": `{{.Nope}}`}, `emitByEngine["lualatex"]`},
		{"one choice only", solver.ControlSelect, "a", []string{"a", "b"}, map[string]string{"*": `{{if eq .Value "b"}}{{.Nope}}{{end}}`}, "Nope"},
		{"a choice, no default", solver.ControlSelect, nil, []string{"a"}, map[string]string{"*": `{{.Nope}}`}, "Nope"},
		{"number for a choice", solver.ControlSelect, 2, []string{"1", "2"}, map[string]string{"*": value}, ""},
		{"text default is escaped", solver.ControlText, "a & b", nil, map[string]string{"*": value}, ""},
		{"empty text", solver.ControlText, "", nil, map[string]string{"*": value}, ""},
		{"empty text, unknown field", solver.ControlText, "", nil, map[string]string{"*": `{{.Nope}}`}, "Nope"},
		{"default of the wrong kind", solver.ControlNumber, "three", nil, map[string]string{"*": value}, "is not a finite number"},
		{"default that is no dimension", solver.ControlDimension, "wide", nil, map[string]string{"*": value}, "is not a TeX dimension"},
		{"choices of another control", solver.ControlNumber, 1, []string{"a"}, map[string]string{"*": value}, ""},
		// No value: the option is off until the author gives one.
		{"no dimension", solver.ControlDimension, "", nil, map[string]string{"*": value}, ""},
		{"no number", solver.ControlNumber, nil, nil, map[string]string{"*": value}, ""},
		{"no value, does not parse", solver.ControlNumber, nil, nil, map[string]string{"*": `{{.Value`}, `emitByEngine["*"]`},
	} {
		o := opt("core", "x", 100)
		o.Control, o.DefaultValue, o.EmitByEngine = tc.control, tc.def, tc.emit
		for _, v := range tc.choices {
			o.Choices = append(o.Choices, solver.OptionChoice{Value: v, Label: v})
		}
		wantOptionError(t, tc.name, o, tc.want)
	}
}

// wantOptionError checks that ValidateOption accepts o (want "") or refuses it with an
// ErrInvalidOption that names o and holds want.
func wantOptionError(t *testing.T, name string, o solver.PreambleOption, want string) {
	t.Helper()
	err := solver.ValidateOption(o)
	if want == "" {
		if err != nil {
			t.Errorf("%s: %v, want valid", name, err)
		}
		return
	}
	if !errors.Is(err, solver.ErrInvalidOption) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), o.ID) {
		t.Errorf("%s: error %v, want ErrInvalidOption for %s with %q", name, err, o.ID, want)
	}
}

func TestCatalog_RegisterGetAll(t *testing.T) {
	t.Parallel()
	c := solver.NewCatalog()
	if got := c.All(); len(got) != 0 {
		t.Fatalf("new catalog All() = %v, want empty", ids(got))
	}
	if _, ok := c.Get("core.hyperref"); ok {
		t.Fatal("Get on empty catalog returned ok")
	}

	want := opt("core", "hyperref", 910)
	want.Requires = []string{"core.xcolor"}
	if err := c.Register(want); err != nil {
		t.Fatal(err)
	}
	got, ok := c.Get("core.hyperref")
	if !ok || got.ID != want.ID || got.Weight != 910 || !slices.Equal(got.Requires, want.Requires) {
		t.Fatalf("Get = %+v, %v", got, ok)
	}
	if err := c.Register(); err != nil {
		t.Fatalf("empty Register: %v", err)
	}
}

func TestCatalog_All_SortedByWeightThenIDRegardlessOfOrder(t *testing.T) {
	t.Parallel()
	opts := []solver.PreambleOption{
		opt("core", "hyperref", 910),
		opt("core", "geometry", 150),
		opt("core", "babel", 230),
		opt("core", "fontspec", 210),
		opt("zz.x", "a", 210),
		opt("aa.x", "z", 210),
		opt("core", "document_class", 100),
	}
	want := []string{"core.document_class", "core.geometry", "aa.x.z", "core.fontspec", "zz.x.a", "core.babel", "core.hyperref"}

	rng := rand.New(rand.NewPCG(1, 2))
	for i := range 20 {
		shuffled := slices.Clone(opts)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		c := solver.NewCatalog()
		// Register in single-option batches on even rounds to vary the path too.
		if i%2 == 0 {
			for _, o := range shuffled {
				if err := c.Register(o); err != nil {
					t.Fatal(err)
				}
			}
		} else if err := c.Register(shuffled...); err != nil {
			t.Fatal(err)
		}
		if got := ids(c.All()); !slices.Equal(got, want) {
			t.Fatalf("round %d: All() = %v, want %v", i, got, want)
		}
	}
}

func TestCatalog_Register_DuplicateIsAtomic(t *testing.T) {
	t.Parallel()
	c := solver.NewCatalog()
	if err := c.Register(opt("core", "geometry", 150)); err != nil {
		t.Fatal(err)
	}

	// Duplicate of an existing ID: nothing from the batch lands.
	err := c.Register(opt("core", "babel", 230), opt("core", "geometry", 160))
	if !errors.Is(err, solver.ErrDuplicateOption) {
		t.Fatalf("want ErrDuplicateOption, got %v", err)
	}
	// Duplicate inside one batch.
	err = c.Register(opt("core", "csquotes", 240), opt("core", "csquotes", 240))
	if !errors.Is(err, solver.ErrDuplicateOption) {
		t.Fatalf("want ErrDuplicateOption for in-batch dup, got %v", err)
	}
	if got := ids(c.All()); !slices.Equal(got, []string{"core.geometry"}) {
		t.Fatalf("after failed batches All() = %v", got)
	}
	if g, _ := c.Get("core.geometry"); g.Weight != 150 {
		t.Fatalf("existing option overwritten: weight %d", g.Weight)
	}
}

func TestCatalog_Register_InvalidIsAtomic(t *testing.T) {
	t.Parallel()
	bad := map[string]solver.PreambleOption{}
	b := opt("core", "badcontrol", 300)
	b.Control = "slider"
	bad["control"] = b
	b = opt("core", "lowweight", 50)
	bad["weight 50"] = b
	b = opt("core", "badcap", 300)
	b.RequiredCapabilities = []string{"opentype_fonts", "telepathy"}
	bad["unknown capability"] = b

	for name, o := range bad {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := solver.NewCatalog()
			err := c.Register(opt("core", "geometry", 150), o, opt("core", "babel", 230))
			if !errors.Is(err, solver.ErrInvalidOption) {
				t.Fatalf("want ErrInvalidOption, got %v", err)
			}
			if got := c.All(); len(got) != 0 {
				t.Fatalf("partial registration: %v", ids(got))
			}
		})
	}
}

func TestCatalog_ReturnsCopies(t *testing.T) {
	t.Parallel()
	in := opt("core", "babel", 230)
	in.Control, in.DefaultValue = solver.ControlSelect, "english"
	in.Choices = []solver.OptionChoice{{Value: "english", Label: "English"}}
	in.Requires = []string{"core.fontspec"}
	in.EngineNotes = map[string]string{"pdflatex": "note"}
	c := solver.NewCatalog()
	if err := c.Register(in); err != nil {
		t.Fatal(err)
	}

	// Mutating the caller's value after Register does not leak in.
	in.Choices[0].Value = "mutated"
	in.Requires[0] = "mutated"
	in.EmitByEngine["*"] = "mutated"

	// Mutating returned values does not leak in either.
	got, _ := c.Get("core.babel")
	got.EngineNotes["pdflatex"] = "mutated"
	all := c.All()
	all[0].Choices[0].Label = "mutated"

	again, _ := c.Get("core.babel")
	if again.Choices[0] != (solver.OptionChoice{Value: "english", Label: "English"}) ||
		again.Requires[0] != "core.fontspec" ||
		again.EmitByEngine["*"] != `\usepackage{babel}` ||
		again.EngineNotes["pdflatex"] != "note" {
		t.Fatalf("catalog content changed through aliasing: %+v", again)
	}
}

func TestCatalog_ConcurrentRegisterAndRead(t *testing.T) {
	t.Parallel()
	c := solver.NewCatalog()
	const writers, readers, perWriter = 25, 25, 20

	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for i := range perWriter {
				o := opt(fmt.Sprintf("ns.w%d", w), fmt.Sprintf("o%d", i), 100+(w*perWriter+i)%900)
				if err := c.Register(o); err != nil {
					t.Errorf("Register: %v", err)
				}
			}
		})
	}
	// All writers also race on one shared ID: exactly one must win.
	var dupWins sync.Map
	for w := range writers {
		wg.Go(func() {
			if err := c.Register(opt("core", "shared", 500)); err == nil {
				dupWins.Store(w, true)
			} else if !errors.Is(err, solver.ErrDuplicateOption) {
				t.Errorf("shared Register: %v", err)
			}
		})
	}
	for range readers {
		wg.Go(func() {
			for range perWriter {
				all := c.All()
				if !slices.IsSortedFunc(all, func(a, b solver.PreambleOption) int {
					if a.Weight != b.Weight {
						return a.Weight - b.Weight
					}
					if a.ID < b.ID {
						return -1
					}
					return 1
				}) {
					t.Error("All() not sorted")
				}
				c.Get("core.shared")
			}
		})
	}
	wg.Wait()

	if got, want := len(c.All()), writers*perWriter+1; got != want {
		t.Fatalf("len(All()) = %d, want %d", got, want)
	}
	wins := 0
	dupWins.Range(func(any, any) bool { wins++; return true })
	if wins != 1 {
		t.Fatalf("shared ID registered %d times, want 1", wins)
	}
}
