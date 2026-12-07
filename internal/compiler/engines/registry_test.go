package engines_test

import (
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
)

// specMatrix is the capability table of specs/03 §2.2, in registry order.
var specMatrix = []struct {
	id          string
	displayName string
	binary      string
	isDefault   bool
	caps        []engines.Capability
}{
	{"lualatex", "LuaLaTeX", "lualatex", true, []engines.Capability{
		"opentype_fonts", "margin_protrusion", "font_expansion", "native_utf8", "bidi_rtl", "lua_scripting",
	}},
	{"xelatex", "XeLaTeX", "xelatex", false, []engines.Capability{
		"opentype_fonts", "margin_protrusion", "native_utf8", "bidi_rtl",
	}},
	{"pdflatex", "pdfLaTeX", "pdflatex", false, []engines.Capability{
		"margin_protrusion", "font_expansion",
	}},
}

func TestRegistry_CapabilityMatrix_MatchesSpec(t *testing.T) {
	t.Parallel()
	r := engines.DefaultRegistry()
	for _, want := range specMatrix {
		t.Run(want.id, func(t *testing.T) {
			t.Parallel()
			e, err := r.Get(want.id)
			if err != nil {
				t.Fatalf("Get(%q): %v", want.id, err)
			}
			if e.ID != want.id || e.DisplayName != want.displayName || e.Binary != want.binary || e.IsDefault != want.isDefault {
				t.Errorf("engine = %+v, want id=%q displayName=%q binary=%q isDefault=%v",
					e, want.id, want.displayName, want.binary, want.isDefault)
			}
			if !slices.Equal(e.Capabilities, want.caps) {
				t.Errorf("Capabilities = %v, want %v", e.Capabilities, want.caps)
			}
			// Has must agree with the matrix for every known capability, both ways.
			for _, c := range engines.AllCapabilities() {
				if got, exp := e.Has(c), slices.Contains(want.caps, c); got != exp {
					t.Errorf("Has(%q) = %v, want %v", c, got, exp)
				}
			}
		})
	}
}

func TestRegistry_All_StableOrder(t *testing.T) {
	t.Parallel()
	r := engines.DefaultRegistry()
	for range 3 {
		var ids []string
		for _, e := range r.All() {
			ids = append(ids, e.ID)
		}
		if want := []string{"lualatex", "xelatex", "pdflatex"}; !slices.Equal(ids, want) {
			t.Fatalf("All() ids = %v, want %v", ids, want)
		}
	}
}

func TestRegistry_Default_IsOnlyLuaLaTeX(t *testing.T) {
	t.Parallel()
	r := engines.DefaultRegistry()
	if got := r.Default(); got.ID != engines.EngineLuaLaTeX || !got.IsDefault {
		t.Fatalf("Default() = %+v, want lualatex with IsDefault", got)
	}
	n := 0
	for _, e := range r.All() {
		if e.IsDefault {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("engines with IsDefault = %d, want 1", n)
	}
}

func TestRegistry_Get_UnknownEngine(t *testing.T) {
	t.Parallel()
	r := engines.DefaultRegistry()
	for _, id := range []string{"context", "", "LuaLaTeX", " lualatex", "lualatex ", "tectonic"} {
		e, err := r.Get(id)
		if !errors.Is(err, engines.ErrEngineNotFound) {
			t.Errorf("Get(%q) err = %v, want ErrEngineNotFound", id, err)
		}
		if e.ID != "" || e.Capabilities != nil {
			t.Errorf("Get(%q) engine = %+v, want zero Engine", id, e)
		}
	}
}

func TestRegistry_Has_UnknownCapability(t *testing.T) {
	t.Parallel()
	e := engines.DefaultRegistry().Default()
	for _, c := range []engines.Capability{"", "OpenType_Fonts", "shell_escape"} {
		if e.Has(c) {
			t.Errorf("lualatex Has(%q) = true, want false", c)
		}
	}
	if (engines.Engine{}).Has(engines.CapNativeUTF8) {
		t.Error("zero Engine Has(native_utf8) = true, want false")
	}
}

func TestCapability_Valid(t *testing.T) {
	t.Parallel()
	all := engines.AllCapabilities()
	if len(all) != 6 {
		t.Fatalf("AllCapabilities() len = %d, want 6", len(all))
	}
	for _, c := range all {
		if !c.Valid() {
			t.Errorf("%q.Valid() = false, want true", c)
		}
	}
	for _, c := range []engines.Capability{"", "unicode", "LUA_SCRIPTING"} {
		if c.Valid() {
			t.Errorf("%q.Valid() = true, want false", c)
		}
	}
}

// Callers must not be able to change the registry through returned values.
func TestRegistry_ReturnedValuesAreCopies(t *testing.T) {
	t.Parallel()
	r := engines.DefaultRegistry()

	all := r.All()
	all[0].Capabilities[0] = "tampered"
	all[0].IsDefault = false
	all[1] = engines.Engine{ID: "context"}

	got, _ := r.Get("lualatex")
	got.Capabilities[1] = "tampered"
	def := r.Default()
	def.Capabilities[2] = "tampered"
	caps := engines.AllCapabilities()
	caps[3] = "tampered"

	for _, want := range specMatrix {
		e, err := r.Get(want.id)
		if err != nil {
			t.Fatalf("Get(%q): %v", want.id, err)
		}
		if !slices.Equal(e.Capabilities, want.caps) || e.IsDefault != want.isDefault {
			t.Errorf("registry mutated: %+v", e)
		}
	}
	if !engines.AllCapabilities()[3].Valid() {
		t.Error("AllCapabilities mutated through returned slice")
	}
}

// Separate registries never share state.
func TestDefaultRegistry_Independent(t *testing.T) {
	t.Parallel()
	a, b := engines.DefaultRegistry(), engines.DefaultRegistry()
	if a == b {
		t.Fatal("DefaultRegistry returned the same pointer twice")
	}
}

func TestRegistry_ConcurrentReads(t *testing.T) {
	t.Parallel()
	r := engines.DefaultRegistry()
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			for _, e := range r.All() {
				e.Capabilities = append(e.Capabilities[:0], "x")
				if _, err := r.Get(e.ID); err != nil {
					t.Error(err)
				}
			}
			d := r.Default()
			d.Capabilities[0] = "x"
			_ = d.Has(engines.CapLuaScripting)
		})
	}
	wg.Wait()
	if got := r.Default(); !slices.Equal(got.Capabilities, specMatrix[0].caps) {
		t.Fatalf("registry mutated under concurrency: %v", got.Capabilities)
	}
}
