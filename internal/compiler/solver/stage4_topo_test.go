package solver

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
)

// s4Opt builds a minimal toggle option with the given ID and weight.
// Dependency fields are set by the caller.
func s4Opt(id string, weight int) PreambleOption {
	return PreambleOption{
		ID: id, Namespace: "core", Control: ControlToggle,
		DefaultValue: true, Weight: weight,
		EmitByEngine: map[string]string{EmitFallbackEngine: "%"},
	}
}

// s4Order runs topoOrder and fails the test on error.
func s4Order(t *testing.T, opts []PreambleOption) []string {
	t.Helper()
	got, err := topoOrder(opts)
	if err != nil {
		t.Fatalf("topoOrder: unexpected error: %v", err)
	}
	return got
}

// s4Cycle runs topoOrder and returns the cycle error, failing the test if the
// error is missing or of another type.
func s4Cycle(t *testing.T, opts []PreambleOption) *ErrCyclicPreambleDependency {
	t.Helper()
	got, err := topoOrder(opts)
	if err == nil {
		t.Fatalf("topoOrder: want cycle error, got order %v", got)
	}
	if got != nil {
		t.Errorf("topoOrder: want nil order on error, got %v", got)
	}
	var cyc *ErrCyclicPreambleDependency
	if !errors.As(err, &cyc) {
		t.Fatalf("errors.As(%T) = false for %v", cyc, err)
	}
	return cyc
}

func TestSolver_Stage4_EmptyInput(t *testing.T) {
	t.Parallel()
	for _, in := range [][]PreambleOption{nil, {}} {
		got, err := topoOrder(in)
		if err != nil || len(got) != 0 {
			t.Errorf("topoOrder(%v) = %v, %v; want empty, nil", in, got, err)
		}
	}
}

func TestSolver_Stage4_TiesBrokenByWeightThenID(t *testing.T) {
	t.Parallel()
	opts := []PreambleOption{
		s4Opt("core.z", 100),
		s4Opt("core.b", 910),
		s4Opt("core.a", 910),
		s4Opt("core.m", 400),
		s4Opt("core.c", 100),
	}
	want := []string{"core.c", "core.z", "core.m", "core.a", "core.b"}
	if got := s4Order(t, opts); !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestSolver_Stage4_EdgesRespected(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		opts func() []PreambleOption
		want []string
	}{
		{
			// Without the edge, weight 100 < 900 would put x first.
			name: "requires puts dependency first despite higher weight",
			opts: func() []PreambleOption {
				x := s4Opt("core.x", 100)
				x.Requires = []string{"core.dep"}
				return []PreambleOption{x, s4Opt("core.dep", 900)}
			},
			want: []string{"core.dep", "core.x"},
		},
		{
			name: "before puts declarer first",
			opts: func() []PreambleOption {
				x := s4Opt("core.x", 900)
				x.Before = []string{"core.y"}
				return []PreambleOption{x, s4Opt("core.y", 100)}
			},
			want: []string{"core.x", "core.y"},
		},
		{
			name: "after puts declarer last",
			opts: func() []PreambleOption {
				x := s4Opt("core.x", 100)
				x.After = []string{"core.y"}
				return []PreambleOption{x, s4Opt("core.y", 900)}
			},
			want: []string{"core.y", "core.x"},
		},
		{
			// cleveref (920) goes before hyperref (910) only because of its
			// Before; the other options keep their weight order.
			name: "constraint only moves the constrained options",
			opts: func() []PreambleOption {
				h := s4Opt("core.hyperref", 910)
				c := s4Opt("core.cleveref", 920)
				c.Before = []string{"core.hyperref"}
				return []PreambleOption{
					s4Opt("core.geometry", 150), h, c, s4Opt("core.xcolor", 400),
				}
			},
			want: []string{"core.geometry", "core.xcolor", "core.cleveref", "core.hyperref"},
		},
		{
			name: "transitive chain",
			opts: func() []PreambleOption {
				a, b, c := s4Opt("core.a", 300), s4Opt("core.b", 200), s4Opt("core.c", 100)
				b.Requires = []string{"core.a"}
				c.After = []string{"core.b"}
				return []PreambleOption{c, b, a}
			},
			want: []string{"core.a", "core.b", "core.c"},
		},
		{
			name: "edges to inactive or unknown options ignored",
			opts: func() []PreambleOption {
				x := s4Opt("core.x", 200)
				x.Requires = []string{"core.inactive"}
				x.Before = []string{"core.unknown"}
				x.After = []string{"plugin.gone"}
				return []PreambleOption{x, s4Opt("core.y", 100)}
			},
			want: []string{"core.y", "core.x"},
		},
		{
			name: "duplicate edges counted once",
			opts: func() []PreambleOption {
				x := s4Opt("core.x", 100)
				x.Requires = []string{"core.y", "core.y"}
				x.After = []string{"core.y", "core.y"}
				y := s4Opt("core.y", 900)
				y.Before = []string{"core.x", "core.x"}
				return []PreambleOption{x, y}
			},
			want: []string{"core.y", "core.x"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := s4Order(t, tt.opts()); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("order = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSolver_Stage4_ShuffledInputGivesIdenticalOrder(t *testing.T) {
	t.Parallel()
	mk := func(id string, w int, req, before, after []string) PreambleOption {
		o := s4Opt(id, w)
		o.Requires, o.Before, o.After = req, before, after
		return o
	}
	opts := []PreambleOption{
		mk("core.class", 100, nil, nil, nil),
		mk("core.geometry", 150, nil, nil, nil),
		mk("core.fontspec", 200, nil, nil, nil),
		mk("core.babel", 220, nil, nil, []string{"core.fontspec"}),
		mk("core.csquotes", 230, []string{"core.babel"}, nil, nil),
		mk("core.microtype", 250, []string{"core.fontspec"}, nil, nil),
		mk("core.xcolor", 400, nil, nil, nil),
		mk("core.graphicx", 400, nil, nil, nil),
		mk("core.ulem", 400, nil, nil, nil),
		mk("core.titlesec", 700, nil, []string{"core.hyperref"}, nil),
		mk("core.fancyhdr", 700, nil, nil, nil),
		mk("core.hyperref", 910, []string{"core.xcolor"}, nil, nil),
		mk("core.bookmark", 920, []string{"core.hyperref"}, nil, nil),
		mk("core.cleveref", 905, nil, nil, []string{"core.hyperref"}),
		mk("core.custom", 500, nil, []string{"core.class"}, []string{"core.missing"}),
	}
	want := s4Order(t, opts)

	rng := rand.New(rand.NewPCG(34, 4))
	for i := range 100 {
		shuffled := make([]PreambleOption, len(opts))
		copy(shuffled, opts)
		rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
		if got := s4Order(t, shuffled); !reflect.DeepEqual(got, want) {
			t.Fatalf("shuffle %d: order = %v, want %v", i, got, want)
		}
	}

	// Sanity: the declared constraints hold in the reference order.
	pos := make(map[string]int, len(want))
	for i, id := range want {
		pos[id] = i
	}
	for _, c := range [][2]string{
		{"core.fontspec", "core.babel"}, {"core.babel", "core.csquotes"},
		{"core.fontspec", "core.microtype"}, {"core.xcolor", "core.hyperref"},
		{"core.titlesec", "core.hyperref"}, {"core.hyperref", "core.bookmark"},
		{"core.hyperref", "core.cleveref"}, {"core.custom", "core.class"},
	} {
		if pos[c[0]] >= pos[c[1]] {
			t.Errorf("%s must come before %s in %v", c[0], c[1], want)
		}
	}
}

func TestSolver_Stage4_MutualBeforeIsCycle(t *testing.T) {
	t.Parallel()
	a, b := s4Opt("core.a", 100), s4Opt("core.b", 100)
	a.Before = []string{"core.b"}
	b.Before = []string{"core.a"}

	cyc := s4Cycle(t, []PreambleOption{b, a})
	if want := []string{"core.a", "core.b"}; !reflect.DeepEqual(cyc.Nodes, want) {
		t.Errorf("Nodes = %v, want %v", cyc.Nodes, want)
	}
	if msg := cyc.Error(); !strings.Contains(msg, "core.a, core.b") {
		t.Errorf("Error() = %q, want it to name the cycle nodes", msg)
	}
}

func TestSolver_Stage4_SelfLoopIsCycle(t *testing.T) {
	t.Parallel()
	for _, field := range []string{"requires", "before", "after"} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			x := s4Opt("core.x", 100)
			switch field {
			case "requires":
				x.Requires = []string{"core.x"}
			case "before":
				x.Before = []string{"core.x"}
			case "after":
				x.After = []string{"core.x"}
			}
			cyc := s4Cycle(t, []PreambleOption{s4Opt("core.free", 100), x})
			if want := []string{"core.x"}; !reflect.DeepEqual(cyc.Nodes, want) {
				t.Errorf("Nodes = %v, want %v", cyc.Nodes, want)
			}
		})
	}
}

func TestSolver_Stage4_DownstreamOfCycleNotReported(t *testing.T) {
	t.Parallel()
	// a <-> b form a cycle; c requires a, d is after c: both are blocked
	// but not on the cycle. e is independent and fine.
	a, b, c, d := s4Opt("core.a", 100), s4Opt("core.b", 100), s4Opt("core.c", 100), s4Opt("core.d", 100)
	a.Before = []string{"core.b"}
	b.Before = []string{"core.a"}
	c.Requires = []string{"core.a"}
	d.After = []string{"core.c"}

	cyc := s4Cycle(t, []PreambleOption{d, c, s4Opt("core.e", 100), b, a})
	if want := []string{"core.a", "core.b"}; !reflect.DeepEqual(cyc.Nodes, want) {
		t.Errorf("Nodes = %v, want %v", cyc.Nodes, want)
	}
}

func TestSolver_Stage4_TwoDisjointCycles(t *testing.T) {
	t.Parallel()
	// Cycle 1: p.a -> p.b -> p.c -> p.a (Requires). Cycle 2: q.x <-> q.y (After).
	pa, pb, pc := s4Opt("p.a", 500), s4Opt("p.b", 500), s4Opt("p.c", 500)
	pb.Requires = []string{"p.a"}
	pc.Requires = []string{"p.b"}
	pa.Requires = []string{"p.c"}
	qx, qy := s4Opt("q.x", 500), s4Opt("q.y", 500)
	qx.After = []string{"q.y"}
	qy.After = []string{"q.x"}

	cyc := s4Cycle(t, []PreambleOption{qy, pc, s4Opt("core.ok", 100), pa, qx, pb})
	want := []string{"p.a", "p.b", "p.c", "q.x", "q.y"}
	if !reflect.DeepEqual(cyc.Nodes, want) {
		t.Errorf("Nodes = %v, want %v", cyc.Nodes, want)
	}
}

func TestSolver_Stage4_CycleThroughInactiveOptionIgnored(t *testing.T) {
	t.Parallel()
	// a -> b -> c -> a would be a cycle, but c is not active.
	a, b := s4Opt("core.a", 200), s4Opt("core.b", 100)
	a.Before = []string{"core.b"}
	b.Before = []string{"core.c"}
	a.After = []string{"core.c"}

	want := []string{"core.a", "core.b"}
	if got := s4Order(t, []PreambleOption{b, a}); !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestSolver_Stage4_InputNotModified(t *testing.T) {
	t.Parallel()
	x := s4Opt("core.x", 100)
	x.Requires = []string{"core.y"}
	opts := []PreambleOption{x, s4Opt("core.y", 200)}
	before := []PreambleOption{x.clone(), opts[1].clone()}

	s4Order(t, opts)
	if !reflect.DeepEqual(opts, before) {
		t.Errorf("input modified: %v, want %v", opts, before)
	}
}
