package exporter

import (
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/preflight"
)

// BuildCompletedEvent is published on export:completed and handed to the onBuildCompleted
// plugin hook, once per produced artifact (references/04 §BuildCompletedEvent, SPLIT).
//
// BuildID is the batch id RunBatch returns, shared by every event of one batch. PageCount is
// 0 for formats without pages (epub, tex-bundle). The trim and bleed values come from the
// profile's PageGeometry. OutputPath is project-relative with "/" separators (D-45, I-01).
type BuildCompletedEvent struct {
	BuildID      string                  `json:"buildId"`
	ProjectID    string                  `json:"projectId"`
	ProfileID    string                  `json:"profileId"`
	ProfileName  string                  `json:"profileName"`
	TargetFormat string                  `json:"targetFormat"`
	OutputPath   string                  `json:"outputPath"`
	PageCount    int                     `json:"pageCount"`
	TrimWidthMm  float64                 `json:"trimWidthMm"`
	TrimHeightMm float64                 `json:"trimHeightMm"`
	BleedMm      float64                 `json:"bleedMm"`
	DurationMs   int64                   `json:"durationMs"`
	PluginData   workspace.PluginDataMap `json:"pluginData,omitempty"`
}

// ExportBatchFinishedPayload is published on export:batch-finished exactly once per started
// batch, after the last event of every profile, when a new batch may start (D-45). Cancelled is
// true when the batch was cancelled before it ended.
type ExportBatchFinishedPayload struct {
	BuildID   string `json:"buildId"`
	Cancelled bool   `json:"cancelled"`
}

// ExportStartedPayload is published on export:started when a worker picks up a profile.
type ExportStartedPayload struct {
	BuildID      string `json:"buildId"`
	ProfileID    string `json:"profileId"`
	ProfileName  string `json:"profileName"`
	TargetFormat string `json:"targetFormat"`
}

// ExportPreflightPayload is published on export:preflight once a profile's pipeline has
// returned with a preflight report. Blocked is true when preflight stopped the export.
type ExportPreflightPayload struct {
	BuildID     string                          `json:"buildId"`
	ProfileID   string                          `json:"profileId"`
	Blocked     bool                            `json:"blocked"`
	Diagnostics []preflight.PreFlightDiagnostic `json:"diagnostics"`
}

// ExportProgressPayload is published on export:progress for every progress report of a
// pipeline (references/06 §EVENTHUB). Pass and TotalPasses are 0 when the pipeline does not
// report TeX passes, which no pipeline does yet.
type ExportProgressPayload struct {
	BuildID     string `json:"buildId"`
	ProfileID   string `json:"profileId"`
	Stage       string `json:"stage"`
	Pass        int    `json:"pass"`
	TotalPasses int    `json:"totalPasses"`
}

// ExportFailedPayload is published on export:failed when one profile fails. Error is the
// value BatchDeps.MapError returns: a *bridge.BridgeError in the app, an ExportError when no
// mapper is set. Both marshal to {code,message,details}.
type ExportFailedPayload struct {
	BuildID   string `json:"buildId"`
	ProfileID string `json:"profileId"`
	Error     error  `json:"error"`
}

// ExportError is the fallback error value of export:failed when BatchDeps.MapError is nil.
// Its JSON shape is the BridgeError shape. The message is generic per code and never carries
// a filesystem path: the raw cause stays in ProfileResult.Err.
type ExportError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

// Error returns "CODE: message".
func (e *ExportError) Error() string { return e.Code + ": " + e.Message }
