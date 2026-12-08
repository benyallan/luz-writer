package solver

// OptionState is the solver's view of one PreambleOption for a given engine
// and set of user values. Stage 1 creates it; later stages update Active and
// AutoActivatedBy. It is serialised in SolveResult.options (D-06).
type OptionState struct {
	ID               string `json:"id"`
	Active           bool   `json:"active"`
	Value            any    `json:"value"`
	DisabledByEngine bool   `json:"disabledByEngine"`
	DisabledReason   string `json:"disabledReason,omitempty"`
	AutoActivatedBy  string `json:"autoActivatedBy,omitempty"`
}
