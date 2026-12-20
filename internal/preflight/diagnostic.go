package preflight

// DiagnosticSeverity classifies a preflight finding.
// Valid values are SeverityError, SeverityWarning and SeverityHint.
type DiagnosticSeverity string

// Severity values. Any error-severity diagnostic stops the export of the
// affected profile before TeX runs; other profiles in a batch continue.
const (
	SeverityError   DiagnosticSeverity = "error"
	SeverityWarning DiagnosticSeverity = "warning"
	SeverityHint    DiagnosticSeverity = "hint"
)

// PreFlightDiagnostic is one finding reported by a preflight rule.
// Its JSON shape is shared with the frontend and must not change without a
// contract update (04-export.min.md §PREFLIGHT).
type PreFlightDiagnostic struct {
	RuleCode   string             `json:"ruleCode"`
	Severity   DiagnosticSeverity `json:"severity"`
	FilePath   string             `json:"filePath"`
	Line       int                `json:"line,omitempty"`
	Column     int                `json:"column,omitempty"`
	Message    string             `json:"message"`
	Suggestion string             `json:"suggestion,omitempty"`
	// AnchorID names the anchor to open in the node of FilePath (D-45). It is empty when the
	// place has no anchor, or when FilePath is not a node document.
	AnchorID string `json:"anchorId,omitempty"`
}
