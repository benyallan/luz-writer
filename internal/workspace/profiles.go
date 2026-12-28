package workspace

import (
	"fmt"
	"maps"
	"slices"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// SaveExportProfiles replaces the export profiles of the open project and
// writes project.luz.json atomically (references/06 §ExportBridge).
//
// It mirrors SaveCompositions: the new manifest is checked with
// workspace.ValidateManifest first; when it is invalid the
// workspace.ValidationErrors are returned and neither the disk nor the
// in-memory manifest changes. An integer of a profile's pluginData outside
// ±(2^53-1) is refused the same way: the frontend sends every profile back, and
// would have rounded it (D-47), and so is a slug that workspace.CheckSlug refuses
// (LW-224). The slice is deep-copied (preambleValues,
// annotationLayers and pluginData included), so the caller may reuse it
// afterwards. It returns ErrProjectNotOpen when no project is open.
func (s *Service) SaveExportProfiles(p []workspace.ExportProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.manifest == nil {
		return ErrProjectNotOpen
	}

	if errs := append(badProfileSlugs(p), unsafeProfileNumbers(p)...); len(errs) > 0 {
		return errs
	}

	next := *s.manifest
	next.ExportProfiles = cloneExportProfiles(p)
	if err := s.writeManifestLocked(next); err != nil {
		return err
	}
	s.manifest = &next
	return nil
}

// badProfileSlugs reports the profiles whose slug workspace.CheckSlug refuses.
func badProfileSlugs(p []workspace.ExportProfile) workspace.ValidationErrors {
	var errs workspace.ValidationErrors
	for i, prof := range p {
		if err := workspace.CheckSlug(prof.Slug); err != nil {
			errs = append(errs, workspace.ValidationError{Path: fmt.Sprintf("exportProfiles[%d].slug", i), Message: err.Error()})
		}
	}
	return errs
}

// unsafeProfileNumbers reports, per plugin namespace of each profile, the first number that
// must be a string (D-47).
func unsafeProfileNumbers(p []workspace.ExportProfile) workspace.ValidationErrors {
	var errs workspace.ValidationErrors
	for i, prof := range p {
		for _, ns := range slices.Sorted(maps.Keys(prof.PluginData)) {
			if at, n, found := workspace.FindUnsafeNumber(prof.PluginData[ns]); found {
				errs = append(errs, workspace.ValidationError{
					Path:    fmt.Sprintf("exportProfiles[%d].pluginData.%s%s", i, ns, at),
					Message: fmt.Sprintf("integers outside ±(2^53-1) must be strings, got %s", n),
				})
			}
		}
	}
	return errs
}

// cloneExportProfiles deep-copies p. A nil slice becomes an empty one, so the
// saved manifest holds "exportProfiles": [] and the in-memory manifest equals
// what a reload of the saved file gives.
func cloneExportProfiles(p []workspace.ExportProfile) []workspace.ExportProfile {
	out := make([]workspace.ExportProfile, len(p))
	for i, prof := range p {
		prof.PreambleValues = cloneAnyMap(prof.PreambleValues)
		if prof.AnnotationLayers != nil {
			layers := make(map[string]string, len(prof.AnnotationLayers))
			for k, v := range prof.AnnotationLayers {
				layers[k] = v
			}
			prof.AnnotationLayers = layers
		}
		prof.PluginData = prof.PluginData.Clone()
		out[i] = prof
	}
	return out
}
