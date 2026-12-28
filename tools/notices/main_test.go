package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const repoRoot = "../.."

// TestNotices_ListsWhatIsShipped fails when the committed file does not list
// the dependencies of the source, or not the texts of the Go modules. It needs
// no node_modules, so it also runs where only the Go tests do;
// `make notices-check` compares the texts of the npm packages too.
func TestNotices_ListsWhatIsShipped(t *testing.T) {
	t.Parallel()
	want := map[string]bool{}
	mods, err := goModules(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	var goTexts []string
	for _, m := range mods {
		want[m.path+" "+m.version] = true
		c, err := m.component() // fails for a license or a copyright holder that nobody has looked up
		if err != nil {
			t.Error(err)
		}
		goTexts = append(goTexts, c.texts...)
	}
	pkgs, err := npmPackages(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkgs {
		want[p.name+" "+p.version] = true
	}
	want["Nunito (font, Latin subset) v16"] = true

	raw, err := os.ReadFile(filepath.Join(repoRoot, outFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range goTexts {
		if !strings.Contains(normalize(string(raw)), text) {
			t.Errorf("a text is missing, run `make notices`: %.80q", text)
		}
	}
	table, _, _ := strings.Cut(string(raw), "## License texts")
	got := map[string]bool{}
	for line := range strings.Lines(table) {
		f := strings.Split(line, " | ")
		if len(f) == 4 && f[0] != "| Name" {
			got[strings.TrimPrefix(f[0], "| ")+" "+f[1]] = true
		}
	}
	for c := range want {
		if !got[c] {
			t.Errorf("%s is missing: run `make notices`", c)
		}
	}
	for c := range got {
		if !want[c] {
			t.Errorf("%s is no longer used: run `make notices`", c)
		}
	}
}

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const (
	mit  = "Permission is hereby granted, free of charge, to any person"
	bsd2 = "Redistribution and use in source\nand binary forms"
	bsd3 = bsd2 + ". Neither the\n name of X"
)

func TestLicenseIDs(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		mit:  {"MIT"},
		bsd2: {"BSD-2-Clause"},
		bsd3: {"BSD-3-Clause"},
		"Apache License\n   Version 2.0, January 2004":                     {"Apache-2.0"},
		"Permission to use, copy, modify, and/or distribute this software": {"ISC"},
		"Permission to use, copy, modify, and distribute this software":    {"ISC"},
		bsd3 + "\n" + mit:      {"BSD-3-Clause", "MIT"},
		"All rights reserved.": nil,
	} {
		if got := licenseIDs(text); !reflect.DeepEqual(got, want) {
			t.Errorf("licenseIDs(%q) = %q, want %q", text, got, want)
		}
	}
}

// TestGoModule_NestedLicenses: the licenses of code copied into a module
// count when the app links it.
func TestGoModule_NestedLicenses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"LICENSE": mit, "license.go": "package m",
		"a/COPYING.txt": bsd3 + "\r\n", "a/b/x.go": "", "a/b/LICENCE": mit + "\n\n",
		"unused/LICENSE": "Apache License Version 2.0",
	})
	m := goModule{path: "m", version: "v1", dir: dir, dirs: []string{dir, filepath.Join(dir, "a", "b")}}
	got, err := m.component()
	want := component{kindGo, "m", "v1", "BSD-3-Clause AND MIT", []string{mit, bsd3}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("component = %+v, %v, want %+v", got, err, want)
	}
	m.dir = filepath.Join(dir, "a", "c")
	write(t, dir, map[string]string{"a/c/LICENSE": "All rights reserved."})
	m.dirs = []string{m.dir}
	if _, err := m.component(); err == nil {
		t.Error("an unknown license was accepted")
	}
}

func TestNpmPackages(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	write(t, root, map[string]string{"frontend/package-lock.json": `{"packages": {
		"": {"name": "app", "version": "0"},
		"node_modules/z": {"version": "2.0.0"},
		"node_modules/z/node_modules/@s/a": {"version": "1.0.0"},
		"node_modules/y/node_modules/@s/a": {"version": "1.0.0"},
		"node_modules/@s/a": {"version": "3.0.0"},
		"node_modules/alias": {"name": "real", "version": "1.0.0"},
		"node_modules/dev": {"version": "1.0.0", "dev": true},
		"node_modules/typescript": {"version": "1.0.0", "devOptional": true}
	}}`})
	pkgs, err := npmPackages(root)
	var got []string
	for _, p := range pkgs {
		got = append(got, p.name+"@"+p.version)
	}
	if want := []string{"@s/a@1.0.0", "@s/a@3.0.0", "real@1.0.0", "z@2.0.0"}; err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("npmPackages = %q, %v, want %q", got, err, want)
	}
}

func TestNpmPackage_Component(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"node_modules/ok/package.json":            `{"version": "1.0.0", "license": "MIT"}`,
		"node_modules/ok/LICENSE.md":              "text",
		"node_modules/ok/NOTICE":                  "notice",
		"node_modules/ok/license.js":              "code",
		"node_modules/@tiptap/x/package.json":     `{"version": "1.0.0", "license": "MIT"}`,
		"node_modules/none/package.json":          `{"version": "1.0.0", "license": "MIT"}`,
		"node_modules/gpl/package.json":           `{"version": "1.0.0", "license": "GPL-3.0"}`,
		"node_modules/gpl/LICENSE":                "text",
		"node_modules/other-version/package.json": `{"version": "2.0.0", "license": "MIT"}`,
		"node_modules/other-version/LICENSE":      "text",
	})
	for name, want := range map[string]string{
		"ok": "", "@tiptap/x": "", "none": "no license file", "gpl": "not known", "other-version": "npm ci", "absent": "npm ci",
	} {
		c, err := npmPackage{"node_modules/" + name, name, "1.0.0"}.component(dir)
		switch {
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: error %v, want %q", name, err, want)
		case want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case name == "ok" && !reflect.DeepEqual(c.texts, []string{"text", "notice"}):
			t.Errorf("ok: texts %q", c.texts)
		case name == "@tiptap/x" && (len(c.texts) != 1 || !strings.Contains(c.texts[0], "Tiptap GmbH")):
			t.Errorf("tiptap: texts %q", c.texts)
		}
	}
}

func TestRender_WritesEachTextOnce(t *testing.T) {
	t.Parallel()
	got := render([]component{
		{kindGo, "a", "v1", "MIT", []string{"T1"}},
		{kindGo, "b", "v2", "MIT", []string{"T2", "T1"}},
	})
	for _, want := range []string{
		"| a | v1 | MIT | [1](#text-1) |\n", "| b | v2 | MIT | [2](#text-2), [1](#text-1) |\n",
		"### Text 1\n\nFor: a v1, b v2\n\n~~~~text\nT1\n~~~~\n", "### Text 2\n\nFor: b v2\n",
	} {
		if strings.Count(got, want) != 1 {
			t.Errorf("no single %q in:\n%s", want, got)
		}
	}
}
