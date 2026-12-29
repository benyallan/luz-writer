// Command notices writes THIRD_PARTY_NOTICES.md: the name, version, license
// id and license text of all third-party code in the app. With -check it
// writes nothing and fails when the file is stale.
//
//	go run ./tools/notices [-check]
//
// It covers:
//   - the Go modules linked in the main package on Linux, Windows and macOS,
//     and the Go standard library, with the notices that stand only in the
//     header of a linked file (headers.go);
//   - the npm packages of frontend/package-lock.json that are not only for
//     development, which is what `npm ls --omit=dev --all` lists;
//   - the font in frontend/src/assets.
//
// It uses no network. The license texts come from the module cache and from
// frontend/node_modules, so `go mod download` and `npm ci` come first.
package main

import (
	"bytes"
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const outFile = "THIRD_PARTY_NOTICES.md"

// tiptapLicense is the LICENSE.md of the Tiptap repository, to which the
// README of each @tiptap package links. The packages hold no license file.
//
//go:embed texts/tiptap.txt
var tiptapLicense string

// component is one third-party work in the app.
type component struct {
	kind, name, version string
	license             string   // SPDX id, or several joined with " AND "
	texts               []string // contents of its license and notice files
}

const (
	kindGo   = "Go modules"
	kindNpm  = "npm packages"
	kindFile = "Files"
)

var kinds = []string{kindGo, kindNpm, kindFile}

func main() {
	check := flag.Bool("check", false, "fail when "+outFile+" is stale, without writing it")
	flag.Parse()
	if err := run(".", *check); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

func run(root string, check bool) error {
	comps, err := collect(root)
	if err != nil {
		return err
	}
	want := render(comps)
	path := filepath.Join(root, outFile)
	if !check {
		return os.WriteFile(path, []byte(want), 0o644)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if normalize(string(got)) != normalize(want) {
		return errors.New(outFile + " is stale: run `make notices` and commit the result")
	}
	return nil
}

func collect(root string) ([]component, error) {
	mods, err := goModules(root, "GOPROXY=off")
	if err != nil {
		return nil, fmt.Errorf("%w (run `go mod download` first)", err)
	}
	var comps []component
	for _, m := range mods {
		c, err := m.component()
		if err != nil {
			return nil, err
		}
		comps = append(comps, c)
	}
	pkgs, err := npmPackages(root)
	if err != nil {
		return nil, err
	}
	for _, p := range pkgs {
		c, err := p.component(filepath.Join(root, "frontend"))
		if err != nil {
			return nil, err
		}
		comps = append(comps, c)
	}
	font, err := os.ReadFile(filepath.Join(root, "frontend", "src", "assets", "fonts", "OFL.txt"))
	if err != nil {
		return nil, err
	}
	return append(comps, component{kindFile, "Nunito (font, Latin subset)", "v16", "OFL-1.1", []string{normalize(string(font))}}), nil
}

// goModule is a module linked in the app. dirs are the directories of its
// linked packages, and files their source and embedded files.
type goModule struct {
	path, version, dir string
	dirs               []string
	files              []string
}

// goModules lists the modules linked in the main package on any system,
// sorted by path, after the standard library. env is added to the
// environment of the go command.
func goModules(root string, env ...string) ([]goModule, error) {
	std := goModule{path: "Go standard library"}
	out, err := goCommand(root, env, "env", "GOROOT")
	if err != nil {
		return nil, err
	}
	std.dir = strings.TrimSpace(out)
	// The version that builds the app: the toolchain line of go.mod, or else its go line. The
	// version that runs this tool may be newer.
	if out, err = goCommand(root, env, "mod", "edit", "-json"); err != nil {
		return nil, err
	}
	var mod struct{ Go, Toolchain string }
	if err := json.Unmarshal([]byte(out), &mod); err != nil {
		return nil, err
	}
	std.version = cmp.Or(mod.Toolchain, "go"+mod.Go)

	byPath := map[string]*goModule{}
	for _, target := range []string{"linux/amd64", "linux/arm64", "windows/amd64", "windows/arm64", "darwin/amd64", "darwin/arm64"} {
		goos, goarch, _ := strings.Cut(target, "/")
		out, err := goCommand(root, append([]string{"GOOS=" + goos, "GOARCH=" + goarch, "CGO_ENABLED=1"}, env...),
			"list", "-tags", "desktop,production,webkit2_41", "-deps", "-f", listFormat, ".")
		if err != nil {
			return nil, err
		}
		for line := range strings.Lines(out) {
			f := strings.Split(strings.TrimRight(line, "\r\n"), "\t")
			if len(f) < 4 {
				continue // the app itself
			}
			m := byPath[f[0]]
			switch {
			case f[0] == "":
				m = &std // no dirs: the license files below GOROOT/src are for code that is not linked
			case m == nil:
				m = &goModule{path: f[0], version: f[1], dir: f[2]}
				byPath[f[0]] = m
				fallthrough
			default:
				m.dirs = append(m.dirs, f[3])
			}
			for _, name := range f[4:] {
				m.files = append(m.files, filepath.Join(f[3], name))
			}
		}
	}
	mods := []goModule{std}
	for _, m := range byPath {
		mods = append(mods, *m)
	}
	slices.SortFunc(mods[1:], func(a, b goModule) int { return strings.Compare(a.path, b.path) })
	return mods, nil
}

// listFormat gives, for each package that is not of the app, the path,
// version and directory of its module (empty for the standard library), its
// own directory, and the files that the compiler reads.
const listFormat = "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}\t{{end}}{{else}}\t\t\t{{end}}" +
	"{{if not (and .Module .Module.Main)}}{{.Dir}}" +
	"{{range .GoFiles}}\t{{.}}{{end}}{{range .CgoFiles}}\t{{.}}{{end}}{{range .CFiles}}\t{{.}}{{end}}" +
	"{{range .MFiles}}\t{{.}}{{end}}{{range .HFiles}}\t{{.}}{{end}}{{range .SFiles}}\t{{.}}{{end}}" +
	"{{range .EmbedFiles}}\t{{.}}{{end}}{{end}}"

func goCommand(root string, env []string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go %s: %w: %s", args[0], err, bytes.TrimSpace(stderr.Bytes()))
	}
	return string(out), nil
}

// component reads the license files at the root of the module and in the
// directories from there to its linked packages: code copied into a module
// has its own. Then it adds the notices of file headers.
func (m goModule) component() (component, error) {
	dirs := map[string]bool{m.dir: true}
	for _, d := range m.dirs {
		for len(d) > len(m.dir) {
			dirs[d] = true
			d = filepath.Dir(d)
		}
	}
	c := component{kind: kindGo, name: m.path, version: m.version}
	var ids []string
	for _, d := range sortedKeys(dirs) {
		texts, err := licenseFiles(d)
		if err != nil {
			return c, err
		}
		for _, t := range texts {
			if !slices.Contains(c.texts, t) {
				c.texts = append(c.texts, t)
			}
			ids = append(ids, licenseIDs(t)...)
		}
	}
	more, err := m.headerNotices(c.texts)
	if err != nil {
		return c, err
	}
	for _, n := range more {
		if t := n.text(); !slices.Contains(c.texts, t) {
			c.texts = append(c.texts, t)
		}
		ids = append(ids, n.license)
	}
	slices.Sort(ids)
	c.license = strings.Join(slices.Compact(ids), " AND ")
	if c.license == "" {
		return c, fmt.Errorf("%s: no known license in %s", m.path, m.dir)
	}
	return c, nil
}

// npmPackage is an entry of package-lock.json. path is relative to
// frontend/, with slashes.
type npmPackage struct{ path, name, version string }

// npmPackages lists the packages that are not only for development, sorted
// by name and version.
func npmPackages(root string) ([]npmPackage, error) {
	raw, err := os.ReadFile(filepath.Join(root, "frontend", "package-lock.json"))
	if err != nil {
		return nil, err
	}
	var lock struct {
		Packages map[string]struct {
			Name, Version    string
			Dev, DevOptional bool
		}
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		return nil, fmt.Errorf("package-lock.json: %w", err)
	}
	var pkgs []npmPackage
	seen := map[string]bool{}
	for _, path := range sortedKeys(lock.Packages) {
		p := lock.Packages[path]
		// devOptional: a development tool that is also an optional peer,
		// such as typescript.
		if path == "" || p.Dev || p.DevOptional {
			continue
		}
		name := p.Name
		if name == "" {
			name = path[strings.LastIndex(path, "node_modules/")+len("node_modules/"):]
		}
		if id := name + "@" + p.Version; !seen[id] {
			seen[id] = true
			pkgs = append(pkgs, npmPackage{path, name, p.Version})
		}
	}
	if len(pkgs) == 0 {
		return nil, errors.New("package-lock.json: no packages")
	}
	slices.SortStableFunc(pkgs, func(a, b npmPackage) int {
		return strings.Compare(a.name+"@"+a.version, b.name+"@"+b.version)
	})
	return pkgs, nil
}

func (p npmPackage) component(frontend string) (component, error) {
	c := component{kind: kindNpm, name: p.name, version: p.version}
	dir := filepath.Join(frontend, filepath.FromSlash(p.path))
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return c, fmt.Errorf("%w (run `npm ci` in frontend first)", err)
	}
	var pkg struct{ Version, License string }
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return c, fmt.Errorf("%s: package.json: %w", p.name, err)
	}
	if pkg.Version != p.version {
		return c, fmt.Errorf("%s: node_modules has %s and package-lock.json %s (run `npm ci` in frontend)", p.name, pkg.Version, p.version)
	}
	if c.license = pkg.License; !slices.Contains(knownIDs, c.license) {
		return c, fmt.Errorf("%s: license %q is not known here: check that it is compatible with Apache-2.0", p.name, c.license)
	}
	if c.texts, err = licenseFiles(dir); err != nil {
		return c, err
	}
	if len(c.texts) == 0 && strings.HasPrefix(p.name, "@tiptap/") && c.license == "MIT" {
		c.texts = []string{normalize(tiptapLicense)}
	}
	if len(c.texts) == 0 {
		return c, fmt.Errorf("%s: no license file", p.name)
	}
	return c, nil
}

var licenseName = regexp.MustCompile(`(?i)^(licen[sc]e|copying|copyright|notice|patents|third)`)

// licenseFiles returns the texts of the license files of dir, by file name.
func licenseFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var texts []string
	for _, e := range entries {
		switch strings.ToLower(filepath.Ext(e.Name())) {
		case ".go", ".js", ".ts", ".json":
			continue
		}
		if e.IsDir() || !licenseName.MatchString(e.Name()) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		texts = append(texts, normalize(string(b)))
	}
	return texts, nil
}

// normalize drops what may differ between copies of a text: line ends,
// space at the end of a line, and empty lines around the text.
func normalize(s string) string {
	s = strings.ReplaceAll(strings.TrimPrefix(s, "\ufeff"), "\r", "")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t\f")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// knownIDs are the licenses in use, all compatible with the Apache-2.0 of
// the app (ADR-0001). The tool refuses any other, so that a person looks.
var knownIDs = []string{"0BSD", "Apache-2.0", "BSD-2-Clause", "BSD-3-Clause", "ISC", "MIT", "PSF-2.0"}

var spaces = regexp.MustCompile(`\s+`)

// licenseIDs recognises the licenses in text, for Go modules, which do not
// declare theirs.
func licenseIDs(text string) []string {
	text = spaces.ReplaceAllString(text, " ")
	var ids []string
	if strings.Contains(text, "Apache License") && strings.Contains(text, "Version 2.0") {
		ids = append(ids, "Apache-2.0")
	}
	if strings.Contains(text, "Redistribution and use in source and binary forms") {
		if strings.Contains(text, "Neither the name") {
			ids = append(ids, "BSD-3-Clause")
		} else {
			ids = append(ids, "BSD-2-Clause")
		}
	}
	if strings.Contains(text, "Permission to use, copy, modify, and") {
		ids = append(ids, "ISC")
	}
	if strings.Contains(text, "Permission is hereby granted, free of charge") {
		ids = append(ids, "MIT")
	}
	return ids
}

// render writes the document. Each text appears once, after the names of
// the components that use it.
func render(comps []component) string {
	var b strings.Builder
	b.WriteString("# Third-party notices\n\n" +
		"Luz Writer includes the third-party works below, each under its own license.\n\n" +
		"This file is generated: run `make notices` after a change in the dependencies, and do not edit it.\n")
	numbers := map[string]int{}
	var texts []string
	users := map[int][]string{}
	for _, kind := range kinds {
		fmt.Fprintf(&b, "\n## %s\n\n| Name | Version | License | Texts |\n|---|---|---|---|\n", kind)
		for _, c := range comps {
			if c.kind != kind {
				continue
			}
			var refs []string
			for _, t := range c.texts {
				n := numbers[t]
				if n == 0 {
					texts = append(texts, t)
					n = len(texts)
					numbers[t] = n
				}
				refs = append(refs, fmt.Sprintf("[%d](#text-%d)", n, n))
				users[n] = append(users[n], c.name+" "+c.version)
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", c.name, c.version, c.license, strings.Join(refs, ", "))
		}
	}
	b.WriteString("\n## License texts\n")
	for i, t := range texts {
		fmt.Fprintf(&b, "\n### Text %d\n\nFor: %s\n\n~~~~text\n%s\n~~~~\n", i+1, strings.Join(users[i+1], ", "), t)
	}
	return b.String()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
