package exporter

import (
	"errors"
	"fmt"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// ErrInvalidProfile is wrapped by every problem ValidateProfile reports. The bridge maps
// it to ERR_VALIDATION_FAILED.
var ErrInvalidProfile = errors.New("exporter: invalid export profile")

// ValidateProfile checks that p can be exported against the compositions comps. It
// collects every problem (it is not fail-fast) and returns them joined with errors.Join,
// or nil. Each problem wraps ErrInvalidProfile and names the JSON field at fault;
// specific problems also wrap:
//
//   - ErrUnknownToken: outputPattern has an unknown {token} or a stray brace;
//   - ErrMissingNodeSlugToken: the composition is split_per_node and outputPattern has
//     no {nodeSlug};
//   - ErrInvalidOutputPattern: outputPattern has a backslash, ends in a folder, or has an
//     extension that does not fit targetFormat (.pdf, .epub; a tex-bundle may have any), or
//     names a reserved project location (the manifest, nodes/, assets/, preambles/, build/);
//   - fsutil.ErrPathTraversal: outputPattern leaves the project or is not portable (an absolute
//     path, "..", a segment ending in a dot or a space, a Windows device name);
//   - workspace.ErrInvalidPageGeometry: pageGeometry is invalid for a TeX format.
//
// Rules: targetFormat is pdf, epub or tex-bundle; compositionId names one of comps;
// outputPattern is non-empty and uses only known tokens; {nodeSlug} is required for a
// split_per_node composition and refused for a merged one (it has no value there);
// preambleSource is solver, custom_file or plugin_preset, and custom_file needs a
// customPreamblePath; pageGeometry is validated only for TeX formats (D-23). engineId is
// not checked here: it is ignored for epub, and for TeX formats the engine registry
// reports an unknown engine at export time.
//
// ValidateProfile is pure: it does not touch the disk and does not resolve the output
// path (ResolveOutputPath and checkOutputTarget check it again with its real values).
func ValidateProfile(p workspace.ExportProfile, comps []workspace.BuildComposition) error {
	var errs []error
	add := func(field string, cause error, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		if cause != nil {
			errs = append(errs, fmt.Errorf("%w: %s: %s: %w", ErrInvalidProfile, field, msg, cause))
			return
		}
		errs = append(errs, fmt.Errorf("%w: %s: %s", ErrInvalidProfile, field, msg))
	}

	switch p.TargetFormat {
	case workspace.FormatPDF, workspace.FormatEPUB, workspace.FormatTexBundle:
	default:
		add("targetFormat", nil, "must be %q, %q or %q, got %q",
			workspace.FormatPDF, workspace.FormatEPUB, workspace.FormatTexBundle, p.TargetFormat)
	}

	var tokens map[string]bool
	if p.OutputPattern == "" {
		add("outputPattern", nil, "must not be empty")
	} else if t, err := patternTokens(p.OutputPattern); err != nil {
		errs = append(errs, fmt.Errorf("%w: outputPattern: %w", ErrInvalidProfile, err))
	} else {
		tokens = t
		if err := checkPatternShape(p.OutputPattern); err != nil {
			errs = append(errs, fmt.Errorf("%w: outputPattern: %w", ErrInvalidProfile, err))
		} else if err := checkPatternExt(p.OutputPattern, p.TargetFormat); err != nil {
			errs = append(errs, fmt.Errorf("%w: outputPattern: %w", ErrInvalidProfile, err))
		} else if err := checkPatternTarget(p.OutputPattern, p.TargetFormat); err != nil {
			errs = append(errs, fmt.Errorf("%w: outputPattern: %w", ErrInvalidProfile, err))
		}
	}

	comp, found := findComposition(comps, p.CompositionID)
	if !found {
		add("compositionId", nil, "composition %q does not exist", p.CompositionID)
	} else if tokens != nil {
		switch comp.Mode {
		case workspace.ModeSplitPerNode:
			if !tokens[tokenNodeSlug] {
				add("outputPattern", ErrMissingNodeSlugToken, "composition %q is %s", comp.ID, comp.Mode)
			}
		case workspace.ModeMerged:
			if tokens[tokenNodeSlug] {
				add("outputPattern", nil, "{nodeSlug} has no value for %s composition %q", comp.Mode, comp.ID)
			}
		}
	}

	switch p.PreambleSource {
	case workspace.PreambleSourceSolver, workspace.PreambleSourcePluginPreset:
	case workspace.PreambleSourceCustomFile:
		if p.CustomPreamblePath == "" {
			add("customPreamblePath", nil, "must not be empty when preambleSource is %q", workspace.PreambleSourceCustomFile)
		}
	default:
		add("preambleSource", nil, "must be %q, %q or %q, got %q",
			workspace.PreambleSourceSolver, workspace.PreambleSourceCustomFile, workspace.PreambleSourcePluginPreset, p.PreambleSource)
	}

	if p.UsesTeX() {
		if err := p.PageGeometry.Validate(); err != nil {
			add("pageGeometry", err, "invalid for %s", p.TargetFormat)
		}
	}

	return errors.Join(errs...)
}

// findComposition returns the composition with the given id.
func findComposition(comps []workspace.BuildComposition, id string) (workspace.BuildComposition, bool) {
	for _, c := range comps {
		if c.ID == id {
			return c, true
		}
	}
	return workspace.BuildComposition{}, false
}
