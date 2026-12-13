package workspace

import "github.com/benyallan/luz-writer/internal/domain/workspace"

// SaveExportProfiles replaces the export profiles of the open project and
// writes project.luz.json atomically (references/06 §ExportBridge).
//
// It mirrors SaveCompositions: the new manifest is checked with
// workspace.ValidateManifest first; when it is invalid the
// workspace.ValidationErrors are returned and neither the disk nor the
// in-memory manifest changes. The slice is deep-copied (preambleValues,
// annotationLayers and pluginData included), so the caller may reuse it
// afterwards. It returns ErrProjectNotOpen when no project is open.
func (s *Service) SaveExportProfiles(p []workspace.ExportProfile) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.manifest == nil {
		return ErrProjectNotOpen
	}

	next := *s.manifest
	next.ExportProfiles = cloneExportProfiles(p)
	if err := s.writeManifestLocked(next); err != nil {
		return err
	}
	s.manifest = &next
	return nil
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
