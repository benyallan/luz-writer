package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

const idProfile2 = "01JD000000000000000000PF02"

func richProfile() workspace.ExportProfile {
	p := workspace.NewDefaultPDFProfile(idProfile2, "Ebook draft", "ebook-draft", idComp)
	p.PreambleValues = map[string]any{"fontSize": "11pt", "nested": map[string]any{"list": []any{"a", "b"}}}
	p.AnnotationLayers = map[string]string{"notes": "footnote"}
	p.PluginData = workspace.PluginDataMap{"com.example.x": {"k": []any{"v"}}}
	return p
}

func TestSaveExportProfiles_DeepCopiesAndWrites(t *testing.T) {
	t.Parallel()
	s, path := openService(t, baseSaveManifest())

	in := []workspace.ExportProfile{profileFor(idComp), richProfile()}
	if err := s.SaveExportProfiles(in); err != nil {
		t.Fatalf("SaveExportProfiles: %v", err)
	}
	want := []workspace.ExportProfile{profileFor(idComp), richProfile()}

	// Mutating the caller's slice and its nested values after the call has no effect.
	in[0].Name = "mutated"
	in[1].PreambleValues["fontSize"] = "99pt"
	in[1].PreambleValues["nested"].(map[string]any)["list"].([]any)[0] = "zz"
	in[1].AnnotationLayers["notes"] = "omit"
	in[1].PluginData["com.example.x"]["k"].([]any)[0] = "mutated"

	got, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.ExportProfiles, want) {
		t.Fatalf("in-memory profiles = %+v, want %+v", got.ExportProfiles, want)
	}
	onDisk := readManifest(t, path)
	if !reflect.DeepEqual(onDisk.ExportProfiles, want) {
		t.Fatalf("on-disk profiles = %+v, want %+v", onDisk.ExportProfiles, want)
	}
	if names := dirNames(t, filepath.Dir(path)); !reflect.DeepEqual(names, []string{"project.luz.json"}) {
		t.Fatalf("directory holds %v, want only project.luz.json (no temp files)", names)
	}
}

func TestSaveExportProfiles_ReloadRoundTrip(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "book")
	s := NewService(nil, nil)
	m, err := s.Create(dir, "Book", "pt-BR")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	p := richProfile()
	p.CompositionID = m.Compositions[0].ID
	if err := s.SaveExportProfiles([]workspace.ExportProfile{p}); err != nil {
		t.Fatalf("SaveExportProfiles: %v", err)
	}
	saved, err := s.Active()
	if err != nil {
		t.Fatal(err)
	}

	s2 := NewService(nil, nil)
	reloaded, err := s2.Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s2.Close() })
	if !reflect.DeepEqual(reloaded, saved) {
		t.Fatalf("reloaded manifest %+v differs from saved %+v", reloaded, saved)
	}
}

func TestSaveExportProfiles_NilSavesEmptyList(t *testing.T) {
	t.Parallel()
	s, path := openService(t, baseSaveManifest())
	if err := s.SaveExportProfiles(nil); err != nil {
		t.Fatalf("SaveExportProfiles(nil): %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"exportProfiles": []`)) {
		t.Fatalf("manifest does not hold an empty exportProfiles list:\n%s", data)
	}
	if s.manifest.ExportProfiles == nil || len(s.manifest.ExportProfiles) != 0 {
		t.Fatalf("in-memory profiles = %#v, want empty non-nil", s.manifest.ExportProfiles)
	}
}

func TestSaveExportProfiles_RejectsInvalidWithoutChangingState(t *testing.T) {
	t.Parallel()
	bad := func(mut func(*workspace.ExportProfile)) []workspace.ExportProfile {
		p := profileFor(idComp)
		mut(&p)
		return []workspace.ExportProfile{p}
	}
	tests := []struct {
		name     string
		profiles []workspace.ExportProfile
		wantPath string
	}{
		{"unknown composition", bad(func(p *workspace.ExportProfile) { p.CompositionID = idMissing }), "exportProfiles[0].compositionId"},
		{"unknown format", bad(func(p *workspace.ExportProfile) { p.TargetFormat = "docx" }), "exportProfiles[0].targetFormat"},
		{"custom_file without path", bad(func(p *workspace.ExportProfile) { p.PreambleSource = workspace.PreambleSourceCustomFile }), "exportProfiles[0].customPreamblePath"},
		{"invalid id", bad(func(p *workspace.ExportProfile) { p.ID = "nope" }), "exportProfiles[0].id"},
		{"slug not in kebab case", bad(func(p *workspace.ExportProfile) { p.Slug = "Print_A5" }), "exportProfiles[0].slug"},
		{"slug too long", bad(func(p *workspace.ExportProfile) { p.Slug = strings.Repeat("a", workspace.MaxSlugLength+1) }), "exportProfiles[0].slug"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, path := openService(t, baseSaveManifest())
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			memBefore := s.manifest

			err = s.SaveExportProfiles(tc.profiles)
			var ves workspace.ValidationErrors
			if !errors.As(err, &ves) {
				t.Fatalf("err = %v, want workspace.ValidationErrors", err)
			}
			found := false
			for _, e := range ves {
				found = found || e.Path == tc.wantPath
			}
			if !found {
				t.Fatalf("errors %v do not include path %q", ves, tc.wantPath)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("manifest on disk changed after a rejected save")
			}
			if s.manifest != memBefore || !reflect.DeepEqual(s.manifest.ExportProfiles, baseSaveManifest().ExportProfiles) {
				t.Fatal("in-memory manifest changed after a rejected save")
			}
		})
	}
}

func TestSaveExportProfiles_NoProjectOpen(t *testing.T) {
	t.Parallel()
	var s Service
	if err := s.SaveExportProfiles([]workspace.ExportProfile{profileFor(idComp)}); !errors.Is(err, ErrProjectNotOpen) {
		t.Fatalf("err = %v, want ErrProjectNotOpen", err)
	}
}

// LW-224: a project saved with another slug still opens, and its other parts can be saved. Only
// saving the profiles asks for the rule.
func TestSaveExportProfiles_OldSlugStillOpens(t *testing.T) {
	t.Parallel()
	m := baseSaveManifest()
	old := profileFor(idComp)
	old.Slug = "Old_Slug"
	m.ExportProfiles = []workspace.ExportProfile{old}
	s, _ := openService(t, m)
	if _, err := s.SaveCompositions(m.Compositions); err != nil {
		t.Errorf("SaveCompositions: %v", err)
	}
	if err := s.SaveExportProfiles(m.ExportProfiles); err == nil {
		t.Error("the profile was saved with its old slug")
	}
	m.ExportProfiles[0].Slug = "old-slug"
	if err := s.SaveExportProfiles(m.ExportProfiles); err != nil {
		t.Errorf("with a new slug: %v", err)
	}
}
