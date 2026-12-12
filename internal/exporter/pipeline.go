package exporter

import (
	"context"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/preflight"
)

// Progress stages a Pipeline reports, in order (LW-052). A pipeline that has no use for a
// stage (one that runs no TeX engine, for example) skips it; the order never changes.
const (
	StagePreflight = "preflight"
	StagePreamble  = "preamble"
	StageBody      = "body"
	StageTex       = "tex"
	StageMetrics   = "metrics"
	StageCopy      = "copy"
)

// ArtifactResult is one file a pipeline produced and copied to its resolved output path.
//
// OutputPath is absolute and inside the project root. PageCount is the exact page count of a
// PDF (0 for formats without pages). NodeSlug is the root node slug of a split_per_node unit,
// "" for a merged composition. DurationMs is the time spent producing this artifact.
type ArtifactResult struct {
	OutputPath string
	PageCount  int
	NodeSlug   string
	DurationMs int64
}

// ProfileResult is the outcome of one profile.
//
// Preflight is the preflight report; when Preflight.Blocked is true the pipeline stopped
// before producing anything and Err wraps ErrPreflightBlocked. Artifacts lists what was
// produced, one per composition unit with content (N for split_per_node). Err is nil on
// success; it concerns this profile only, and a batch goes on with its other profiles
// (BLOCK_POLICY). On error Artifacts is empty, since outputs are copied only once every unit
// built; the one exception is a failure to remove the build directory after a successful run,
// which keeps the Artifacts that were written and reports the cleanup error in Err.
type ProfileResult struct {
	ProfileID string
	Preflight preflight.Report
	Artifacts []ArtifactResult
	Err       error
}

// Pipeline exports one profile. progress, when non-nil, is called with a stage (Stage*) and
// a completion percentage (0..100, never decreasing) as the run advances. Run never panics on
// a bad profile: every failure is reported in ProfileResult.Err. Implementations are safe for
// concurrent use, one Run per profile.
type Pipeline interface {
	Run(ctx context.Context, p workspace.ExportProfile, progress func(stage string, pct int)) ProfileResult
}
