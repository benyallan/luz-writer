package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"sync"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

const (
	idProject = "01JD0000000000000000000000"
	idP1      = "01JD0000000000000000000P01" // group, top level
	idC1      = "01JD0000000000000000000C01" // content, under P1
	idS1      = "01JD0000000000000000000S01" // content, under C1
	idS2      = "01JD0000000000000000000S02" // content, under C1, excluded
	idC2      = "01JD0000000000000000000C02" // group, under P1
	idS3      = "01JD0000000000000000000S03" // content, under C2
	idP2      = "01JD0000000000000000000P02" // content, top level, excluded
	idC3      = "01JD0000000000000000000C03" // content, under P2
	idP3      = "01JD0000000000000000000P03" // content, top level
	idComp    = "01JD000000000000000000CA01"
	idComp2   = "01JD000000000000000000CA02"
	idProfile = "01JD000000000000000000PF01"
	idMissing = "01JD0000000000000000000ZZZ"
)

// fixtureTree is a 3-level tree mixing group and content nodes:
//
//	P1 (group)            depth 0
//	  C1 (content)        depth 1
//	    S1 (content)      depth 2
//	    S2 (content, excluded)
//	  C2 (group)          depth 1
//	    S3 (content)      depth 2
//	P2 (content, excluded) depth 0
//	  C3 (content)        depth 1
//	P3 (content)          depth 0
func fixtureTree() []workspace.NodeItem {
	return []workspace.NodeItem{
		{ID: idP1, Title: "Part One", Slug: "part-one", Children: []workspace.NodeItem{
			{ID: idC1, Title: "Chapter One", Slug: "chapter-one", HasContent: true,
				PluginData: workspace.PluginDataMap{"com.example.x": {"k": "v"}},
				Children: []workspace.NodeItem{
					{ID: idS1, Title: "Section One", Slug: "section-one", HasContent: true},
					{ID: idS2, Title: "Section Two", Slug: "section-two", HasContent: true, ExcludeFromDefaultBuild: true},
				}},
			{ID: idC2, Title: "Chapter Two", Slug: "chapter-two", Children: []workspace.NodeItem{
				{ID: idS3, Title: "Section Three", Slug: "section-three", HasContent: true},
			}},
		}},
		{ID: idP2, Title: "Notes", Slug: "notes", HasContent: true, ExcludeFromDefaultBuild: true, Children: []workspace.NodeItem{
			{ID: idC3, Title: "Note One", Slug: "note-one", HasContent: true},
		}},
		{ID: idP3, Title: "Epilogue", Slug: "epilogue", HasContent: true},
	}
}

func fixtureManifest(comps ...workspace.BuildComposition) workspace.ProjectManifest {
	return workspace.ProjectManifest{
		SchemaVersion:   workspace.SchemaVersion,
		ProjectID:       idProject,
		Title:           "Book",
		DefaultLanguage: "pt-BR",
		EngineConfig:    workspace.EngineConfiguration{DefaultEngine: "lualatex"},
		Tree:            fixtureTree(),
		Compositions:    comps,
	}
}

func comp(mode, strategy string, respect bool, nodeIDs ...string) workspace.BuildComposition {
	return workspace.BuildComposition{
		ID: idComp, Name: "Test", Mode: mode,
		Selection: workspace.CompositionSelection{Strategy: strategy, NodeIDs: nodeIDs, RespectExcludeFlag: respect},
	}
}

// unitView is a compact, comparable view of a ResolvedUnit.
type unitView struct {
	Root  string
	Slug  string
	Nodes []string // "<id>@<depth>"
}

func view(units []ResolvedUnit) []unitView {
	out := make([]unitView, len(units))
	for i, u := range units {
		v := unitView{Root: u.RootNodeID, Slug: u.RootSlug, Nodes: []string{}}
		if len(u.Nodes) != len(u.Depths) {
			panic(fmt.Sprintf("unit %d: %d nodes but %d depths", i, len(u.Nodes), len(u.Depths)))
		}
		for j, n := range u.Nodes {
			v.Nodes = append(v.Nodes, fmt.Sprintf("%s@%d", n.ID, u.Depths[j]))
		}
		out[i] = v
	}
	return out
}

func at(id string, depth int) string { return fmt.Sprintf("%s@%d", id, depth) }

func TestResolveComposition_Orders(t *testing.T) {
	t.Parallel()
	merged, split := workspace.ModeMerged, workspace.ModeSplitPerNode
	all, explicit := workspace.StrategyAll, workspace.StrategyExplicit

	tests := []struct {
		name string
		comp workspace.BuildComposition
		want []unitView
	}{
		{
			name: "merged/all",
			comp: comp(merged, all, false),
			want: []unitView{{Nodes: []string{
				at(idC1, 1), at(idS1, 2), at(idS2, 2), at(idS3, 2), at(idP2, 0), at(idC3, 1), at(idP3, 0),
			}}},
		},
		{
			name: "merged/all respecting exclude flag",
			comp: comp(merged, all, true),
			want: []unitView{{Nodes: []string{at(idC1, 1), at(idS1, 2), at(idS3, 2), at(idP3, 0)}}},
		},
		{
			name: "merged/explicit keeps declared order and subtrees",
			comp: comp(merged, explicit, false, idP3, idC2, idC1),
			want: []unitView{{Nodes: []string{at(idP3, 0), at(idS3, 2), at(idC1, 1), at(idS1, 2), at(idS2, 2)}}},
		},
		{
			name: "merged/explicit respecting exclude flag",
			comp: comp(merged, explicit, true, idP2, idC1, idP3),
			want: []unitView{{Nodes: []string{at(idC1, 1), at(idS1, 2), at(idP3, 0)}}},
		},
		{
			name: "merged/explicit overlapping ids emit each node once",
			comp: comp(merged, explicit, false, idC1, idP1),
			want: []unitView{{Nodes: []string{at(idC1, 1), at(idS1, 2), at(idS2, 2), at(idS3, 2)}}},
		},
		{
			name: "merged/explicit node inside excluded subtree is skipped",
			comp: comp(merged, explicit, true, idC3),
			want: []unitView{{Nodes: []string{}}},
		},
		{
			name: "split_per_node/explicit",
			comp: comp(split, explicit, false, idC2, idP2, idS1),
			want: []unitView{
				{Root: idC2, Slug: "chapter-two", Nodes: []string{at(idS3, 2)}},
				{Root: idP2, Slug: "notes", Nodes: []string{at(idP2, 0), at(idC3, 1)}},
				{Root: idS1, Slug: "section-one", Nodes: []string{at(idS1, 2)}},
			},
		},
		{
			name: "split_per_node/explicit respecting exclude flag drops excluded roots",
			comp: comp(split, explicit, true, idC1, idP2, idC3),
			want: []unitView{
				{Root: idC1, Slug: "chapter-one", Nodes: []string{at(idC1, 1), at(idS1, 2)}},
			},
		},
		{
			name: "split_per_node/explicit overlapping units are independent",
			comp: comp(split, explicit, false, idP1, idC1),
			want: []unitView{
				{Root: idP1, Slug: "part-one", Nodes: []string{at(idC1, 1), at(idS1, 2), at(idS2, 2), at(idS3, 2)}},
				{Root: idC1, Slug: "chapter-one", Nodes: []string{at(idC1, 1), at(idS1, 2), at(idS2, 2)}},
			},
		},
		{
			name: "split_per_node/all is one unit per root node",
			comp: comp(split, all, false),
			want: []unitView{
				{Root: idP1, Slug: "part-one", Nodes: []string{at(idC1, 1), at(idS1, 2), at(idS2, 2), at(idS3, 2)}},
				{Root: idP2, Slug: "notes", Nodes: []string{at(idP2, 0), at(idC3, 1)}},
				{Root: idP3, Slug: "epilogue", Nodes: []string{at(idP3, 0)}},
			},
		},
		{
			name: "split_per_node/all respecting exclude flag",
			comp: comp(split, all, true),
			want: []unitView{
				{Root: idP1, Slug: "part-one", Nodes: []string{at(idC1, 1), at(idS1, 2), at(idS3, 2)}},
				{Root: idP3, Slug: "epilogue", Nodes: []string{at(idP3, 0)}},
			},
		},
		{
			name: "split_per_node/explicit group root emits only its content descendants",
			comp: comp(split, explicit, true, idC2),
			want: []unitView{{Root: idC2, Slug: "chapter-two", Nodes: []string{at(idS3, 2)}}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := fixtureManifest(tc.comp)
			got, err := ResolveComposition(m, idComp)
			if err != nil {
				t.Fatalf("ResolveComposition: %v", err)
			}
			if g := view(got); !reflect.DeepEqual(g, tc.want) {
				t.Fatalf("units\n got: %+v\nwant: %+v", g, tc.want)
			}
		})
	}
}

func TestResolveComposition_ContentFreeRootYieldsEmptyUnit(t *testing.T) {
	t.Parallel()
	m := fixtureManifest(comp(workspace.ModeSplitPerNode, workspace.StrategyExplicit, true, idC2))
	// Exclude S3 so the group C2 has no content left.
	m.Tree[0].Children[1].Children[0].ExcludeFromDefaultBuild = true
	got, err := ResolveComposition(m, idComp)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].RootNodeID != idC2 || len(got[0].Nodes) != 0 || len(got[0].Depths) != 0 {
		t.Fatalf("got %+v, want one empty unit rooted at C2", view(got))
	}
}

func TestResolveComposition_SelectsByID(t *testing.T) {
	t.Parallel()
	a := comp(workspace.ModeMerged, workspace.StrategyExplicit, false, idP3)
	b := comp(workspace.ModeMerged, workspace.StrategyExplicit, false, idS1)
	b.ID = idComp2
	got, err := ResolveComposition(fixtureManifest(a, b), idComp2)
	if err != nil {
		t.Fatal(err)
	}
	if g := view(got); len(g) != 1 || !reflect.DeepEqual(g[0].Nodes, []string{at(idS1, 2)}) {
		t.Fatalf("got %+v", g)
	}
}

func TestResolveComposition_Errors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		comp workspace.BuildComposition
		id   string
		want error
	}{
		{"unknown composition id", comp(workspace.ModeMerged, workspace.StrategyAll, false), idMissing, ErrCompositionNotFound},
		{"empty composition id", comp(workspace.ModeMerged, workspace.StrategyAll, false), "", ErrCompositionNotFound},
		{"unknown mode", comp("split_per_root_selection", workspace.StrategyAll, false), idComp, ErrInvalidComposition},
		{"unknown strategy", comp(workspace.ModeMerged, "some", false), idComp, ErrInvalidComposition},
		{"explicit id missing from tree", comp(workspace.ModeMerged, workspace.StrategyExplicit, false, idC1, idMissing), idComp, ErrInvalidComposition},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			units, err := ResolveComposition(fixtureManifest(tc.comp), tc.id)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if units != nil {
				t.Fatalf("units = %+v, want nil", units)
			}
		})
	}
}

func TestResolveComposition_DoesNotAliasManifest(t *testing.T) {
	t.Parallel()
	m := fixtureManifest(comp(workspace.ModeMerged, workspace.StrategyAll, false))
	before := fixtureManifest(comp(workspace.ModeMerged, workspace.StrategyAll, false))

	units, err := ResolveComposition(m, idComp)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range units[0].Nodes {
		if n.Children != nil {
			t.Fatalf("node %s: Children = %v, want nil", n.ID, n.Children)
		}
	}
	// C1 carries pluginData; mutating the result must not reach the manifest.
	c1 := units[0].Nodes[0]
	if c1.ID != idC1 {
		t.Fatalf("first node = %s, want C1", c1.ID)
	}
	c1.PluginData["com.example.x"]["k"] = "changed"
	units[0].Nodes[0].Title = "changed"

	if !reflect.DeepEqual(m, before) {
		t.Fatal("ResolveComposition result aliases the manifest")
	}
}

// --- SaveCompositions -------------------------------------------------------

func profileFor(compositionID string) workspace.ExportProfile {
	return workspace.NewDefaultPDFProfile(idProfile, "Print", "print", compositionID)
}

// openService writes m as project.luz.json in a temp dir and returns a Service
// holding it, plus the manifest path.
func openService(t *testing.T, m workspace.ProjectManifest) (*Service, string) {
	t.Helper()
	if err := workspace.ValidateManifest(m); err != nil {
		t.Fatalf("fixture manifest is invalid: %v", err)
	}
	root := t.TempDir()
	path := filepath.Join(root, "project.luz.json")
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	fsys, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fsys.Close() })
	mm := m
	return &Service{root: root, manifest: &mm, fsys: fsys}, path
}

func readManifest(t *testing.T, path string) workspace.ProjectManifest {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m workspace.ProjectManifest
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("manifest on disk is not valid JSON: %v", err)
	}
	return m
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	sort.Strings(names)
	return names
}

func baseSaveManifest() workspace.ProjectManifest {
	m := fixtureManifest(comp(workspace.ModeMerged, workspace.StrategyAll, true))
	m.ExportProfiles = []workspace.ExportProfile{profileFor(idComp)}
	return m
}

func TestSaveCompositions_WritesAtomicallyAndUpdatesMemory(t *testing.T) {
	t.Parallel()
	s, path := openService(t, baseSaveManifest())

	newComps := []workspace.BuildComposition{
		comp(workspace.ModeMerged, workspace.StrategyAll, true),
		{ID: idComp2, Name: "Split", Mode: workspace.ModeSplitPerNode,
			Selection: workspace.CompositionSelection{Strategy: workspace.StrategyExplicit, NodeIDs: []string{idC1, idP3}}},
	}
	if _, err := s.SaveCompositions(newComps); err != nil {
		t.Fatalf("SaveCompositions: %v", err)
	}

	// The caller's slice is copied.
	newComps[1].Selection.NodeIDs[0] = idMissing
	newComps[1].Name = "mutated"

	onDisk := readManifest(t, path)
	if len(onDisk.Compositions) != 2 || onDisk.Compositions[1].Name != "Split" ||
		!reflect.DeepEqual(onDisk.Compositions[1].Selection.NodeIDs, []string{idC1, idP3}) {
		t.Fatalf("compositions on disk = %+v", onDisk.Compositions)
	}
	if !reflect.DeepEqual(s.manifest.Compositions, onDisk.Compositions) {
		t.Fatalf("in-memory compositions %+v differ from disk %+v", s.manifest.Compositions, onDisk.Compositions)
	}
	if err := workspace.ValidateManifest(onDisk); err != nil {
		t.Fatalf("saved manifest is invalid: %v", err)
	}
	// The rest of the manifest is preserved, including pluginData.
	gotTree, _ := json.Marshal(onDisk.Tree)
	wantTree, _ := json.Marshal(fixtureTree())
	if string(gotTree) != string(wantTree) {
		t.Fatal("tree changed on disk")
	}
	if got := dirNames(t, filepath.Dir(path)); !reflect.DeepEqual(got, []string{"project.luz.json"}) {
		t.Fatalf("directory holds %v, want only project.luz.json (no temp files)", got)
	}

	// The saved compositions resolve.
	units, err := ResolveComposition(*s.manifest, idComp2)
	if err != nil || len(units) != 2 {
		t.Fatalf("resolve saved composition: %v, %d units", err, len(units))
	}
}

func TestSaveCompositions_RejectsInvalidWithoutTouchingDisk(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		comps    []workspace.BuildComposition
		wantPath string
	}{
		{"invalid mode", []workspace.BuildComposition{comp("split_per_root_selection", workspace.StrategyAll, false)}, "compositions[0].mode"},
		{"empty mode", []workspace.BuildComposition{comp("", workspace.StrategyAll, false)}, "compositions[0].mode"},
		{"invalid strategy", []workspace.BuildComposition{comp(workspace.ModeMerged, "some", false)}, "compositions[0].selection.strategy"},
		{"explicit id missing from tree", []workspace.BuildComposition{comp(workspace.ModeMerged, workspace.StrategyExplicit, false, idMissing)}, "compositions[0].selection.nodeIds[0]"},
		{"invalid id", []workspace.BuildComposition{{ID: "nope", Name: "x", Mode: workspace.ModeMerged,
			Selection: workspace.CompositionSelection{Strategy: workspace.StrategyAll}}}, "compositions[0].id"},
		{"composition still used by a profile is removed", nil, "exportProfiles[0].compositionId"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, path := openService(t, baseSaveManifest())
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			memBefore := s.manifest

			_, err = s.SaveCompositions(tc.comps)
			var ves workspace.ValidationErrors
			if !errors.As(err, &ves) {
				t.Fatalf("err = %v, want workspace.ValidationErrors", err)
			}
			found := false
			for _, e := range ves {
				if e.Path == tc.wantPath {
					found = true
				}
			}
			if !found {
				t.Fatalf("errors %v do not include path %q", ves, tc.wantPath)
			}

			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			infoAfter, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(after) != string(before) || !infoAfter.ModTime().Equal(info.ModTime()) {
				t.Fatal("manifest file changed after a rejected save")
			}
			if got := dirNames(t, filepath.Dir(path)); !reflect.DeepEqual(got, []string{"project.luz.json"}) {
				t.Fatalf("directory holds %v after a rejected save", got)
			}
			if s.manifest != memBefore || !reflect.DeepEqual(*s.manifest, baseSaveManifest()) {
				t.Fatal("in-memory manifest changed after a rejected save")
			}
		})
	}
}

func TestSaveCompositions_NoProjectOpen(t *testing.T) {
	t.Parallel()
	var s Service
	if _, err := s.SaveCompositions([]workspace.BuildComposition{comp(workspace.ModeMerged, workspace.StrategyAll, false)}); !errors.Is(err, ErrProjectNotOpen) {
		t.Fatalf("err = %v, want ErrProjectNotOpen", err)
	}
}

func TestSaveCompositions_Concurrent(t *testing.T) {
	t.Parallel()
	s, path := openService(t, baseSaveManifest())

	const writers, readers = 20, 30
	var wg sync.WaitGroup
	errs := make(chan error, writers+readers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := comp(workspace.ModeMerged, workspace.StrategyAll, i%2 == 0)
			c.Name = fmt.Sprintf("writer-%02d", i)
			_, err := s.SaveCompositions([]workspace.BuildComposition{c})
			errs <- err
		}(i)
	}
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.mu.RLock()
			m := *s.manifest
			s.mu.RUnlock()
			_, err := ResolveComposition(m, idComp)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	onDisk := readManifest(t, path)
	if !reflect.DeepEqual(onDisk.Compositions, s.manifest.Compositions) {
		t.Fatalf("disk %+v and memory %+v disagree after concurrent saves", onDisk.Compositions, s.manifest.Compositions)
	}
	if got := dirNames(t, filepath.Dir(path)); !reflect.DeepEqual(got, []string{"project.luz.json"}) {
		t.Fatalf("directory holds %v, want no temp files", got)
	}
}
