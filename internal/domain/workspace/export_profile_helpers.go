package workspace

import (
	"errors"
	"fmt"
	"math"
)

// Default values used by NewDefaultPDFProfile (references/04 §ExportProfile).
const (
	DefaultEngineID      = "lualatex"
	DefaultOutputPattern = "exports/{projectSlug}-{profileSlug}.pdf"
)

// ErrInvalidPageGeometry is wrapped by every error returned from
// PageGeometry.Validate, so callers can match it with errors.Is.
var ErrInvalidPageGeometry = errors.New("invalid page geometry")

// NewDefaultPDFProfile returns a PDF ExportProfile with the documented defaults:
// engine lualatex, solver preamble, A5-like 148x210 mm trim, no bleed, margins
// top 20 / bottom 25 / inner 22 / outer 18 mm, mirrored, enabled in batch and
// output pattern DefaultOutputPattern.
func NewDefaultPDFProfile(id, name, slug, compositionID string) ExportProfile {
	return ExportProfile{
		ID:             id,
		Name:           name,
		Slug:           slug,
		EnabledInBatch: true,
		CompositionID:  compositionID,
		TargetFormat:   FormatPDF,
		OutputPattern:  DefaultOutputPattern,
		EngineID:       DefaultEngineID,
		PreambleSource: PreambleSourceSolver,
		PageGeometry: PageGeometry{
			TrimWidthMm:    148,
			TrimHeightMm:   210,
			BleedMm:        0,
			MarginTopMm:    20,
			MarginBottomMm: 25,
			MarginInnerMm:  22,
			MarginOuterMm:  18,
			MirrorMargins:  true,
		},
	}
}

// PaperWidthMm is the physical sheet width: trim width plus bleed on both sides.
func (g PageGeometry) PaperWidthMm() float64 {
	return g.TrimWidthMm + 2*g.BleedMm
}

// PaperHeightMm is the physical sheet height: trim height plus bleed on both sides.
func (g PageGeometry) PaperHeightMm() float64 {
	return g.TrimHeightMm + 2*g.BleedMm
}

// Validate checks that the trim is strictly positive, that bleed and margins
// are non-negative, and that the margins leave a non-empty text block
// (inner+outer < trim width, top+bottom < trim height). NaN and infinite
// values are rejected. Every returned error wraps ErrInvalidPageGeometry.
func (g PageGeometry) Validate() error {
	fields := []struct {
		name     string
		value    float64
		positive bool
	}{
		{"trimWidthMm", g.TrimWidthMm, true},
		{"trimHeightMm", g.TrimHeightMm, true},
		{"bleedMm", g.BleedMm, false},
		{"marginTopMm", g.MarginTopMm, false},
		{"marginBottomMm", g.MarginBottomMm, false},
		{"marginInnerMm", g.MarginInnerMm, false},
		{"marginOuterMm", g.MarginOuterMm, false},
	}
	for _, f := range fields {
		if math.IsNaN(f.value) || math.IsInf(f.value, 0) {
			return fmt.Errorf("%w: %s must be a finite number", ErrInvalidPageGeometry, f.name)
		}
		if f.positive && f.value <= 0 {
			return fmt.Errorf("%w: %s must be greater than 0, got %g", ErrInvalidPageGeometry, f.name, f.value)
		}
		if !f.positive && f.value < 0 {
			return fmt.Errorf("%w: %s must not be negative, got %g", ErrInvalidPageGeometry, f.name, f.value)
		}
	}
	if g.MarginInnerMm+g.MarginOuterMm >= g.TrimWidthMm {
		return fmt.Errorf("%w: marginInnerMm+marginOuterMm (%g) must be less than trimWidthMm (%g)",
			ErrInvalidPageGeometry, g.MarginInnerMm+g.MarginOuterMm, g.TrimWidthMm)
	}
	if g.MarginTopMm+g.MarginBottomMm >= g.TrimHeightMm {
		return fmt.Errorf("%w: marginTopMm+marginBottomMm (%g) must be less than trimHeightMm (%g)",
			ErrInvalidPageGeometry, g.MarginTopMm+g.MarginBottomMm, g.TrimHeightMm)
	}
	return nil
}

// UsesTeX reports whether the profile goes through the TeX toolchain
// (FormatPDF or FormatTexBundle); FormatEPUB and unknown formats do not.
func (p ExportProfile) UsesTeX() bool {
	return p.TargetFormat == FormatPDF || p.TargetFormat == FormatTexBundle
}
