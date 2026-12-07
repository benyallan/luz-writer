package engines

import (
	"errors"
	"fmt"
	"slices"
)

// Capability is a TeX engine feature that preamble options can require
// (specs/03 §2.1).
type Capability string

// The six engine capabilities defined by specs/03 §2.1.
const (
	CapOpenTypeFonts    Capability = "opentype_fonts"
	CapMarginProtrusion Capability = "margin_protrusion"
	CapFontExpansion    Capability = "font_expansion"
	CapNativeUTF8       Capability = "native_utf8"
	CapBidiRTL          Capability = "bidi_rtl"
	CapLuaScripting     Capability = "lua_scripting"
)

// allCapabilities lists every known capability in spec order.
var allCapabilities = [...]Capability{
	CapOpenTypeFonts,
	CapMarginProtrusion,
	CapFontExpansion,
	CapNativeUTF8,
	CapBidiRTL,
	CapLuaScripting,
}

// AllCapabilities returns the six known capabilities in spec order. The
// returned slice is a fresh copy that callers may modify.
func AllCapabilities() []Capability {
	return slices.Clone(allCapabilities[:])
}

// Valid reports whether c is one of the six known capabilities.
func (c Capability) Valid() bool {
	return slices.Contains(allCapabilities[:], c)
}

// Engine IDs of the built-in engines.
const (
	EngineLuaLaTeX = "lualatex"
	EngineXeLaTeX  = "xelatex"
	EnginePDFLaTeX = "pdflatex"
)

// ErrEngineNotFound is returned when an engine ID is not in the registry. The
// bridge maps it to ERR_ENGINE_NOT_FOUND.
var ErrEngineNotFound = errors.New("engine not found")

// Engine describes a TeX engine and its capabilities (specs/03 §2.2).
type Engine struct {
	ID, DisplayName, Binary string
	IsDefault               bool
	Capabilities            []Capability
}

// Has reports whether the engine has capability c.
func (e Engine) Has(c Capability) bool {
	return slices.Contains(e.Capabilities, c)
}

// clone returns a copy of e that shares no memory with it.
func (e Engine) clone() Engine {
	e.Capabilities = slices.Clone(e.Capabilities)
	return e
}

// Registry is an immutable, ordered set of engines. It is safe for concurrent
// use: every accessor returns copies, so callers cannot change its contents.
type Registry struct {
	engines []Engine // registration order; exactly one has IsDefault
}

// DefaultRegistry returns a new registry holding the three built-in engines in
// the order lualatex, xelatex, pdflatex. lualatex is the default engine.
func DefaultRegistry() *Registry {
	return &Registry{engines: []Engine{
		{
			ID:           EngineLuaLaTeX,
			DisplayName:  "LuaLaTeX",
			Binary:       "lualatex",
			IsDefault:    true,
			Capabilities: AllCapabilities(),
		},
		{
			ID:          EngineXeLaTeX,
			DisplayName: "XeLaTeX",
			Binary:      "xelatex",
			Capabilities: []Capability{
				CapOpenTypeFonts,
				CapMarginProtrusion,
				CapNativeUTF8,
				CapBidiRTL,
			},
		},
		{
			ID:          EnginePDFLaTeX,
			DisplayName: "pdfLaTeX",
			Binary:      "pdflatex",
			Capabilities: []Capability{
				CapMarginProtrusion,
				CapFontExpansion,
			},
		},
	}}
}

// Get returns the engine with the given ID. Lookup is exact and
// case-sensitive. An unknown ID returns an error wrapping ErrEngineNotFound.
func (r *Registry) Get(id string) (Engine, error) {
	for _, e := range r.engines {
		if e.ID == id {
			return e.clone(), nil
		}
	}
	return Engine{}, fmt.Errorf("engines: %w: %q", ErrEngineNotFound, id)
}

// Default returns the default engine.
func (r *Registry) Default() Engine {
	for _, e := range r.engines {
		if e.IsDefault {
			return e.clone()
		}
	}
	// Unreachable: DefaultRegistry always has exactly one default engine.
	return Engine{}
}

// All returns every engine in registration order.
func (r *Registry) All() []Engine {
	out := make([]Engine, len(r.engines))
	for i, e := range r.engines {
		out[i] = e.clone()
	}
	return out
}
