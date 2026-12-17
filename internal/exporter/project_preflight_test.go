package exporter

import (
	"context"
	"errors"
	"reflect"
	"testing"

	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// TestProjectPreflight_MatchesPDFPipeline checks that ProjectPreflight reports exactly what
// the pdf pipeline's own preflight reports, for a clean profile, a split profile and a profile
// blocked by a custom preamble.
func TestProjectPreflight_MatchesPDFPipeline(t *testing.T) {
	cases := map[string]struct {
		files map[string]string
	}{
		"merged clean":   {nil},
		"split":          {nil},
		"custom blocked": {map[string]string{"preambles/custom.tex": "\\directlua{os.exit(1)}\n"}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s, _ := plProject(t, c.files)
			p := plProfile(plCompMerged)
			switch name {
			case "split":
				p = plSplit(plProfile(plCompMerged))
			case "custom blocked":
				p = plCustom(p)
			}
			solv := coreSolver(t)
			got, err := NewProjectPreflight(s, nil, solv).Run(context.Background(), p)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			res := plPipeline(t, s, &fakeTex{}, 1).Run(context.Background(), p, func(string, int) {})
			if !reflect.DeepEqual(got, res.Preflight) {
				t.Fatalf("ProjectPreflight = %+v\npipeline preflight = %+v", got, res.Preflight)
			}
			if name == "custom blocked" && !got.Blocked {
				t.Fatalf("custom preamble profile not blocked: %+v", got)
			}
		})
	}
}

func TestProjectPreflight_NoProjectOpen(t *testing.T) {
	s := wsvc.NewService(nil, nil)
	_, err := NewProjectPreflight(s, nil, coreSolver(t)).Run(context.Background(), plProfile(plCompMerged))
	if !errors.Is(err, wsvc.ErrProjectNotOpen) {
		t.Fatalf("err = %v, want ErrProjectNotOpen", err)
	}
}
