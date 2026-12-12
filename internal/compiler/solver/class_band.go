package solver

import "fmt"

// Weight band of the class/global category (references/03 §WEIGHT BANDS):
// \documentclass and whatever must come with it.
const (
	classBandMin = 100
	classBandMax = 149
)

// SolveClassBand runs the solver in Batch mode over the options of the
// class/global category only (Weight 100–149), with userValues and no Forced
// options or page geometry. It serves custom_file export profiles, whose
// \documentclass line the export emits itself before the author preamble
// (D-37). A Requires entry naming an option outside the band is treated as
// requiring nothing, so options of other categories never activate or render.
// Values for options outside the band are ignored.
//
// Errors are those of Solve in Batch mode: an unknown engineID wraps
// engines.ErrEngineNotFound, a conflict inside the band wraps
// ErrPreambleConflict, a cycle wraps *ErrCyclicPreambleDependency and a
// template failure wraps ErrRenderOption.
func (s *Solver) SolveClassBand(engineID string, userValues map[string]any) (SolveResult, error) {
	band := NewCatalog()
	var opts []PreambleOption
	for _, o := range s.cat.All() {
		if o.Weight >= classBandMin && o.Weight <= classBandMax {
			opts = append(opts, o)
		}
	}
	if err := band.Register(opts...); err != nil {
		// Unreachable: every option was validated and unique in s.cat.
		return emptyResult(engineID), fmt.Errorf("solver: class band: %w", err)
	}
	sub := &Solver{cat: band, reg: s.reg}
	return sub.solve(SolveInput{EngineID: engineID, UserValues: userValues, Mode: Batch}, nil)
}
