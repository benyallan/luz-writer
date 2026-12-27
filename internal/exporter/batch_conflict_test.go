package exporter

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// slowOutputConflicts is the definition of outputConflicts: every path against every other.
func slowOutputConflicts(outs [][]string) map[int]outputConflict {
	found := map[int]outputConflict{}
	for i := range outs {
		for j := range outs {
			if _, done := found[i]; done || i == j {
				continue
			}
			for n, x := range outs[i] {
				if slices.ContainsFunc(outs[j], func(y string) bool { return overlappingOutputs(x, y) }) {
					found[i] = outputConflict{with: j, out: n}
					break
				}
			}
		}
	}
	return found
}

func TestOutputConflicts_AgreesWithComparingEveryPair(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewPCG(1, 2))
	names := []string{"a", "A", "b", "ab", "c"}
	conflicts := 0
	for range 3000 {
		outs := make([][]string, 1+r.IntN(4))
		for i := range outs {
			for range r.IntN(4) {
				p := absPath("/p")
				for range 1 + r.IntN(3) {
					p = filepath.Join(p, names[r.IntN(len(names))])
				}
				outs[i] = append(outs[i], p)
			}
		}
		got, want := outputConflicts(outs), slowOutputConflicts(outs)
		if !maps.Equal(got, want) {
			t.Fatalf("%q:\n%v, want\n%v", outs, got, want)
		}
		conflicts += len(want)
	}
	if conflicts == 0 {
		t.Error("no conflict in any case; the test proves nothing")
	}
}

// 20 profiles of 2000 chapters: every pair would be 760 million comparisons.
func TestOutputConflicts_ManyChapters(t *testing.T) {
	t.Parallel()
	outs := make([][]string, 20)
	for i := range outs {
		for n := range 2000 {
			outs[i] = append(outs[i], absPath(fmt.Sprintf("/p/exports/%d/chapter-%d.pdf", i, n)))
		}
	}
	start := time.Now()
	if got := outputConflicts(outs); len(got) != 0 {
		t.Fatalf("conflicts = %v", got)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
}
