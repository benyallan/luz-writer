package workspace

import "github.com/benyallan/luz-writer/internal/domain/workspace"

// SaveEngineConfig replaces the engineConfig of the open project and writes project.luz.json
// atomically (D-39). It returns a deep copy of the saved manifest, for the
// project:manifest-updated event.
//
// cfg is deep-copied: the caller may change its PreambleOptions map or CustomPreambleFile
// afterwards without affecting the stored config. A nil PreambleOptions is stored as an empty
// map. The new manifest is checked with
// workspace.ValidateManifest first. When that check or the write fails, the error is returned
// and neither the disk nor the in-memory manifest changes.
//
// SaveEngineConfig does not check the config against the engine registry, the preamble catalog
// or the project tree: TypographyBridge.SaveEngineConfig does that before calling it.
func (s *Service) SaveEngineConfig(cfg workspace.EngineConfiguration) (*workspace.ProjectManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.manifest == nil {
		return nil, ErrProjectNotOpen
	}

	next := cloneManifest(s.manifest)
	next.EngineConfig = workspace.EngineConfiguration{
		DefaultEngine:   cfg.DefaultEngine,
		PreambleOptions: cloneAnyMap(cfg.PreambleOptions),
	}
	if next.EngineConfig.PreambleOptions == nil {
		// Saved as {} rather than null, so memory equals what a reload of the file gives.
		next.EngineConfig.PreambleOptions = map[string]any{}
	}
	if cfg.CustomPreambleFile != nil {
		p := *cfg.CustomPreambleFile
		next.EngineConfig.CustomPreambleFile = &p
	}
	if err := s.writeManifestLocked(*next); err != nil {
		return nil, err
	}
	s.manifest = next
	return cloneManifest(next), nil
}
