package plugins_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/plugins"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "manifests", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func parseValid(t *testing.T) plugins.PluginManifest {
	t.Helper()
	m, err := plugins.ParseManifest(readFixture(t, "valid.json"))
	if err != nil {
		t.Fatalf("valid.json: %v", err)
	}
	return m
}

func TestParseManifest_ValidFixtureRoundTripsByteStable(t *testing.T) {
	t.Parallel()
	raw := readFixture(t, "valid.json")
	m, err := plugins.ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), raw) {
		t.Fatalf("round trip differs:\n got: %s\nwant: %s", buf.Bytes(), raw)
	}
	// A second pass is stable too.
	m2, err := plugins.ParseManifest(buf.Bytes())
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	if m2.Contributes.ExportPresets[0].PluginData["com.example.cover-studio"]["spine"] != "auto" {
		t.Fatalf("pluginData not preserved: %#v", m2.Contributes.ExportPresets[0].PluginData)
	}
	if m.Pricing.OfflineGraceDays != 14 {
		t.Fatalf("explicit offlineGraceDays = %d, want 14", m.Pricing.OfflineGraceDays)
	}
}

func TestParseManifest_OfflineGraceDaysDefaultsTo30(t *testing.T) {
	t.Parallel()
	m, err := plugins.ParseManifest(readFixture(t, "default-grace.json"))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if m.Pricing.OfflineGraceDays != plugins.DefaultOfflineGraceDays || plugins.DefaultOfflineGraceDays != 30 {
		t.Fatalf("offlineGraceDays = %d, want 30", m.Pricing.OfflineGraceDays)
	}
}

func TestParseManifest_RejectsInvalidFixtures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		file string
		want string
	}{
		{"unknown-field.json", `unknown field "email"`},
		{"bad-id.json", "id: must be reverse-DNS"},
		{"non-semver.json", "version: must be SemVer"},
		{"unknown-permission.json", `permissions[1]: unknown permission "fs:write-anywhere"`},
		{"entrypoint-dotdot.json", `entrypoints.backend: must not contain ".."`},
		{"foreign-namespace.json", "contributes.structuralRoles[0]: must be \"org.example.minimal.\""},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			t.Parallel()
			_, err := plugins.ParseManifest(readFixture(t, tc.file))
			assertInvalid(t, err, tc.want)
		})
	}
}

func TestParseManifest_RejectsMalformedInput(t *testing.T) {
	t.Parallel()
	valid := readFixture(t, "default-grace.json")
	cases := map[string][]byte{
		"empty":         nil,
		"not an object": []byte(`[]`),
		"truncated":     valid[:len(valid)/2],
		"trailing data": append(append([]byte{}, valid...), []byte(`{}`)...),
		"wrong type":    bytes.Replace(valid, []byte(`"permissions": []`), []byte(`"permissions": "workspace:read"`), 1),
		"unknown nested field in preset": []byte(strings.Replace(string(readFixture(t, "valid.json")),
			`"slug": "a5-novel",`, `"slug": "a5-novel", "colour": "red",`, 1)),
	}
	for name, b := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := plugins.ParseManifest(b); !errors.Is(err, plugins.ErrInvalidManifest) {
				t.Fatalf("err = %v, want ErrInvalidManifest", err)
			}
		})
	}
}

// A manifest has one reading: Go's decoder would take the last duplicate and ignore the case of a
// field name, JSON.parse would not (LW-138).
func TestParseManifest_RejectsAmbiguousKeys(t *testing.T) {
	t.Parallel()
	valid := string(readFixture(t, "valid.json"))
	cases := []struct{ name, old, new, want string }{
		{"top-level duplicate", `"name": "Cover Studio",`, `"name": "Cover Studio", "name": "Cover Studio",`, "name: duplicate key"},
		{"duplicate written with an escape", `"name": "Cover Studio",`, `"name": "Cover Studio", "n\u0061me": "Other",`, "name: duplicate key"},
		{"top-level case", `"schemaVersion"`, `"SCHEMAVERSION"`, `SCHEMAVERSION: key must be written "schemaVersion"`},
		{"id in capitals", `"id": "com.example.cover-studio",`, `"ID": "com.example.cover-studio",`, `ID: key must be written "id"`},
		{"both spellings", `"id": "com.example.cover-studio",`, `"id": "com.example.cover-studio", "Id": "com.example.other",`, `Id: key must be written "id"`},
		{"letter that folds to ASCII", `"sku"`, `"\u017fku"`, `pricing.ſku: key must be written "sku"`},
		{"nested object", `"model": "paid",`, `"Model": "paid",`, `pricing.Model: key must be written "model"`},
		{"object in a list", `"slug": "a5-novel",`, `"slug": "a5-novel", "slug": "b",`, "contributes.exportPresets[0].slug: duplicate key"},
		{"struct below a list", `"bleedMm"`, `"bleedMM"`, `contributes.exportPresets[0].pageGeometry.bleedMM: key must be written "bleedMm"`},
		{"list in a list", `"value": "3"`, `"Value": "3"`, `contributes.propertySchemas[0].options[1].Value: key must be written "value"`},
		{"behind a pointer", `"equals": true`, `"Equals": true`, `contributes.propertySchemas[0].visibleWhen.Equals: key must be written "equals"`},
		{"map key", `"*": "`, `"*": "", "*": "`, "contributes.preambleOptions[0].emitByEngine.*: duplicate key"},
		{"free-form data", `"spine": "auto"`, `"spine": "auto", "deep": [{"a": 1, "a": 2}]`,
			"contributes.exportPresets[0].pluginData.com.example.cover-studio.deep[0].a: duplicate key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := strings.Replace(valid, tc.old, tc.new, 1)
			if b == valid {
				t.Fatalf("fixture lacks %q", tc.old)
			}
			_, err := plugins.ParseManifest([]byte(b))
			assertInvalid(t, err, plugins.ErrInvalidManifest.Error()+": "+tc.want)
		})
	}
}

// Keys of free-form data are not fields: two that differ in case are two keys. The same key may
// also be used in two different objects.
func TestParseManifest_FreeFormKeysKeepTheirCase(t *testing.T) {
	t.Parallel()
	b := strings.Replace(string(readFixture(t, "valid.json")), `"spine": "auto"`,
		`"spine": "auto", "Spine": 1, "ID": "x", "list": [{"id": 1}, {"id": 2}]`, 1)
	m, err := plugins.ParseManifest([]byte(b))
	if err != nil {
		t.Fatal(err)
	}
	data := m.Contributes.ExportPresets[0].PluginData["com.example.cover-studio"]
	if len(data) != 4 || data["spine"] != "auto" || data["ID"] != "x" {
		t.Fatalf("pluginData = %#v", data)
	}
}

// Nesting that encoding/json refuses fails before the keys are walked.
func TestParseManifest_RejectsDeepNesting(t *testing.T) {
	t.Parallel()
	// The brackets stay open: a million levels fit in MaxManifestSize, enough to overflow the
	// stack of a walk that starts without that check.
	const depth = 1_000_000
	b := []byte(`{"id":` + strings.Repeat("[", depth))
	_, err := plugins.ParseManifest(b)
	assertInvalid(t, err, "exceeded max depth")
}

// A long key above many levels must not be copied once per level: that would take gigabytes.
func TestParseManifest_LongKeyAboveDeepNesting(t *testing.T) {
	const depth = 9_000
	key := strings.Repeat("k", 1<<19)
	b := []byte(`{"` + key + `":` + strings.Repeat("[", depth) + strings.Repeat("]", depth) + `}`)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := plugins.ParseManifest(b)
	runtime.ReadMemStats(&after)
	assertInvalid(t, err, "unknown field")
	if got := after.TotalAlloc - before.TotalAlloc; got > 200<<20 {
		t.Fatalf("allocated %d MiB", got>>20)
	}
}

// White space counts: the limit is on the bytes of the file. One byte more is refused before
// anything is decoded, so even a file that is not JSON gets the size error.
func TestParseManifest_SizeLimit(t *testing.T) {
	t.Parallel()
	valid := readFixture(t, "valid.json")
	full := append(valid, bytes.Repeat([]byte(" "), plugins.MaxManifestSize-len(valid))...)
	if _, err := plugins.ParseManifest(full); err != nil {
		t.Fatalf("a manifest of exactly the limit: %v", err)
	}
	for name, b := range map[string][]byte{
		"valid JSON": append(full, ' '),
		"not JSON":   bytes.Repeat([]byte("x"), plugins.MaxManifestSize+1),
	} {
		_, err := plugins.ParseManifest(b)
		if err == nil {
			t.Fatalf("%s: one byte over the limit was accepted", name)
		}
		assertInvalid(t, err, "plugin.json has 1048577 bytes, limit is 1048576")
	}
}

func assertInvalid(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error containing %q", want)
	}
	if !errors.Is(err, plugins.ErrInvalidManifest) {
		t.Fatalf("err %v does not wrap ErrInvalidManifest", err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("err = %v\nwant substring %q", err, want)
	}
}

func TestValidateManifest_ValidFixturePasses(t *testing.T) {
	t.Parallel()
	if err := plugins.ValidateManifest(parseValid(t)); err != nil {
		t.Fatal(err)
	}
}

func TestValidateManifest_Rules(t *testing.T) {
	t.Parallel()
	const ns = "com.example.cover-studio"
	cases := []struct {
		name string
		mut  func(m *plugins.PluginManifest)
		want string // empty means valid
	}{
		// schemaVersion
		{"schema version", func(m *plugins.PluginManifest) { m.SchemaVersion = "2.0.0" }, "schemaVersion: must be"},

		// id (D-25)
		{"id single segment", func(m *plugins.PluginManifest) { m.ID = "coverstudio" }, "id: must be reverse-DNS"},
		{"id core", func(m *plugins.PluginManifest) { m.ID = "core" }, "id: must be reverse-DNS"},
		{"id uppercase", func(m *plugins.PluginManifest) { m.ID = "com.Example.cover" }, "id: must be reverse-DNS"},
		{"id underscore", func(m *plugins.PluginManifest) { m.ID = "com.example.cover_studio" }, "id: must be reverse-DNS"},
		{"id empty segment", func(m *plugins.PluginManifest) { m.ID = "com..cover" }, "id: must be reverse-DNS"},
		{"id trailing dot", func(m *plugins.PluginManifest) { m.ID = "com.example." }, "id: must be reverse-DNS"},
		{"id empty", func(m *plugins.PluginManifest) { m.ID = "" }, "id: must be reverse-DNS"},

		// text fields
		{"name empty", func(m *plugins.PluginManifest) { m.Name = " " }, "name: must not be empty"},
		{"description empty", func(m *plugins.PluginManifest) { m.Description = "" }, "description: must not be empty"},

		// version
		{"version two parts", func(m *plugins.PluginManifest) { m.Version = "1.2" }, "version: must be SemVer"},
		{"version v prefix", func(m *plugins.PluginManifest) { m.Version = "v1.2.3" }, "version: must be SemVer"},
		{"version leading zero", func(m *plugins.PluginManifest) { m.Version = "01.2.3" }, "version: must be SemVer"},
		{"version prerelease ok", func(m *plugins.PluginManifest) { m.Version = "1.0.0-rc.1" }, ""},

		// publisher
		{"publisher id", func(m *plugins.PluginManifest) { m.Publisher.ID = "" }, "publisher.id: must not be empty"},
		{"publisher name", func(m *plugins.PluginManifest) { m.Publisher.Name = "" }, "publisher.name: must not be empty"},
		{"fingerprint prefix", func(m *plugins.PluginManifest) {
			m.Publisher.PublicKeyFingerprint = strings.Replace(m.Publisher.PublicKeyFingerprint, "sha256:", "md5:", 1)
		}, "publisher.publicKeyFingerprint"},
		{"fingerprint short", func(m *plugins.PluginManifest) { m.Publisher.PublicKeyFingerprint = "sha256:9f86d0" }, "publisher.publicKeyFingerprint"},
		{"fingerprint uppercase", func(m *plugins.PluginManifest) {
			m.Publisher.PublicKeyFingerprint = strings.ToUpper(m.Publisher.PublicKeyFingerprint)
		}, "publisher.publicKeyFingerprint"},

		// pricing
		{"pricing model", func(m *plugins.PluginManifest) { m.Pricing.Model = "subscription" }, "pricing.model: must be"},
		{"pricing free", func(m *plugins.PluginManifest) { m.Pricing.Model = "free"; m.Pricing.SKU = "" }, ""},
		{"pricing freemium", func(m *plugins.PluginManifest) { m.Pricing.Model = "freemium" }, ""},
		{"grace negative", func(m *plugins.PluginManifest) { m.Pricing.OfflineGraceDays = -1 }, "pricing.offlineGraceDays: must be positive"},
		{"grace zero after parse", func(m *plugins.PluginManifest) { m.Pricing.OfflineGraceDays = 0 }, "pricing.offlineGraceDays: must be positive"},

		// permissions
		{"permission unknown", func(m *plugins.PluginManifest) { m.Permissions = append(m.Permissions, "fs:read") }, `unknown permission "fs:read"`},
		{"permission duplicate", func(m *plugins.PluginManifest) {
			m.Permissions = append(m.Permissions, plugins.PermWorkspaceRead)
		}, `permissions[3]: duplicate permission "workspace:read"`},
		{"permissions all six", func(m *plugins.PluginManifest) { m.Permissions = plugins.KnownPermissions() }, ""},
		{"permissions none", func(m *plugins.PluginManifest) { m.Permissions = nil }, ""},

		// entrypoints
		{"entry dotdot", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = "../backend.js" }, `entrypoints.backend: must not contain ".."`},
		{"entry dotdot only", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = ".." }, `entrypoints.backend: must not contain ".."`},
		{"entry absolute", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = "/etc/passwd" }, "entrypoints.backend: must be relative"},
		{"entry drive letter", func(m *plugins.PluginManifest) { m.Entrypoints.Frontend = "C:/panel.html" }, "entrypoints.frontend: must be relative"},
		{"entry drive relative", func(m *plugins.PluginManifest) { m.Entrypoints.Frontend = "c:panel.html" }, "entrypoints.frontend: must be relative"},
		{"entry backslash", func(m *plugins.PluginManifest) { m.Entrypoints.Frontend = `dist\panel.html` }, "entrypoints.frontend: must use forward slashes"},
		{"entry backslash dotdot", func(m *plugins.PluginManifest) { m.Entrypoints.Frontend = `..\..\x.html` }, "entrypoints.frontend: must use forward slashes"},
		{"entry unclean", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = "./dist/backend.js" }, "entrypoints.backend: must be a clean relative file path"},
		{"entry double slash", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = "dist//backend.js" }, "entrypoints.backend: must be a clean relative file path"},
		{"entry dot", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = "." }, "entrypoints.backend: must be a clean relative file path"},
		{"entry trailing slash", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = "dist/" }, "entrypoints.backend: must be a clean relative file path"},
		{"entry spaces", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = "  " }, "entrypoints.backend: must not be blank"},
		{"entry tab", func(m *plugins.PluginManifest) { m.Entrypoints.Frontend = "\t" }, "entrypoints.frontend: must not be blank"},
		{"entry NUL", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = "dist/a\x00.js" }, "entrypoints.backend: must not contain NUL"},
		{"entry dots in name ok", func(m *plugins.PluginManifest) { m.Entrypoints.Backend = "dist/..backend.js" }, ""},
		{"entries absent", func(m *plugins.PluginManifest) {
			m.Entrypoints = plugins.Entrypoints{}
			m.Contributes.Panels = nil
		}, ""},
		{"panels need frontend", func(m *plugins.PluginManifest) { m.Entrypoints.Frontend = "" }, "entrypoints.frontend: must be set when contributes.panels"},

		// export presets
		{"preset foreign id", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].ID = "com.other.a5-novel"
		}, "contributes.exportPresets[0].id: must be"},
		{"preset ULID id", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].ID = "01HZX5Y6Z7A8B9C0D1E2F3G4H5"
		}, "contributes.exportPresets[0].id: must be"},
		{"preset nested id", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].ID = ns + ".a.b"
		}, "contributes.exportPresets[0].id: must be"},
		{"preset prefix trick", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].ID = ns + "-evil.a5"
		}, "contributes.exportPresets[0].id: must be"},
		{"preset duplicate", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets = append(m.Contributes.ExportPresets, m.Contributes.ExportPresets[0])
		}, "contributes.exportPresets[1].id: duplicate"},
		{"preset name", func(m *plugins.PluginManifest) { m.Contributes.ExportPresets[0].Name = "" }, "contributes.exportPresets[0].name: must not be empty"},
		{"preset format", func(m *plugins.PluginManifest) { m.Contributes.ExportPresets[0].TargetFormat = "docx" }, "contributes.exportPresets[0].targetFormat"},
		{"preset custom file", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].PreambleSource = workspace.PreambleSourceCustomFile
			m.Contributes.ExportPresets[0].CustomPreamblePath = "preambles/x.tex"
		}, "contributes.exportPresets[0].preambleSource"},
		{"preset custom path", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].CustomPreamblePath = "preambles/x.tex"
		}, "contributes.exportPresets[0].customPreamblePath: must be empty"},
		{"preset solver source ok", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].PreambleSource = workspace.PreambleSourceSolver
		}, ""},
		{"preset bad geometry", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].PageGeometry.TrimWidthMm = 0
		}, "contributes.exportPresets[0].pageGeometry"},
		{"preset epub zero geometry ok (D-23)", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].TargetFormat = workspace.FormatEPUB
			m.Contributes.ExportPresets[0].PageGeometry = workspace.PageGeometry{}
			m.Contributes.ExportPresets[0].OutputPattern = "exports/{projectSlug}.epub"
		}, ""},
		{"preset pattern leaves the project", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `../../x.pdf`
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern leaves from inside", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `exports/../../x.pdf`
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern absolute", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `/tmp/x.pdf`
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern empty", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = ``
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern unknown token", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `{title}.pdf`
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern backslash", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `exports\x.pdf`
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern folder", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `exports/`
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern extension", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `exports/x.epub`
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern reserved", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `assets/x.pdf`
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern manifest", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `project.luz.json`
			m.Contributes.ExportPresets[0].TargetFormat = "tex-bundle"
		}, "contributes.exportPresets[0].outputPattern: "},
		{"preset pattern node slug ok", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `exports/{profileSlug}/{nodeSlug}-{date}.pdf`
		}, ""},
		{"preset pattern zip ok", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].OutputPattern = `exports/{projectSlug}.zip`
			m.Contributes.ExportPresets[0].TargetFormat = "tex-bundle"
		}, ""},
		{"preset values of core and of another plugin ok", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].PreambleValues = map[string]any{"core.document_class": "book", "org.other.plugin.size": 1}
		}, ""},
		{"preset value without namespace", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].PreambleValues = map[string]any{"core.babel": "english", "babel": "english"}
		}, `contributes.exportPresets[0].preambleValues: "babel" is not an option id`},
		{"preset data of another plugin", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].PluginData = workspace.PluginDataMap{ns: {"a": 1}, "org.other.plugin": {"a": 1}}
		}, `contributes.exportPresets[0].pluginData: must only hold data of the plugin itself, "com.example.cover-studio", got "org.other.plugin"`},
		{"preset without values and data ok", func(m *plugins.PluginManifest) {
			m.Contributes.ExportPresets[0].PreambleValues, m.Contributes.ExportPresets[0].PluginData = nil, nil
		}, ""},

		// structural roles
		{"role foreign", func(m *plugins.PluginManifest) { m.Contributes.StructuralRoles = []string{"verse"} }, "contributes.structuralRoles[0]: must be"},
		{"role uppercase", func(m *plugins.PluginManifest) { m.Contributes.StructuralRoles = []string{ns + ".Verse"} }, "contributes.structuralRoles[0]: must be"},
		{"role bare id", func(m *plugins.PluginManifest) { m.Contributes.StructuralRoles = []string{ns} }, "contributes.structuralRoles[0]: must be"},
		{"role duplicate", func(m *plugins.PluginManifest) {
			m.Contributes.StructuralRoles = []string{ns + ".verse", ns + ".verse"}
		}, "contributes.structuralRoles[1]: duplicate"},

		// property schemas
		{"descriptor foreign namespace", func(m *plugins.PluginManifest) {
			m.Contributes.PropertySchemas[0].Namespace = "com.other.plugin"
		}, "contributes.propertySchemas[0].namespace: must be the plugin id"},
		{"descriptor core namespace", func(m *plugins.PluginManifest) {
			m.Contributes.PropertySchemas[0].Namespace = "core"
		}, "contributes.propertySchemas[0].namespace: must be the plugin id"},
		{"descriptor invalid", func(m *plugins.PluginManifest) {
			m.Contributes.PropertySchemas[0].Control = "slider"
		}, "contributes.propertySchemas[0]: ast: invalid property descriptor"},
		{"descriptor duplicate", func(m *plugins.PluginManifest) {
			m.Contributes.PropertySchemas = append(m.Contributes.PropertySchemas, m.Contributes.PropertySchemas[0])
		}, "contributes.propertySchemas[1].key: duplicate block property"},
		{"descriptor same key other target ok", func(m *plugins.PluginManifest) {
			d := m.Contributes.PropertySchemas[0]
			d.Target = "span"
			m.Contributes.PropertySchemas = append(m.Contributes.PropertySchemas, d)
		}, ""},

		// preamble options
		{"option foreign namespace", func(m *plugins.PluginManifest) {
			m.Contributes.PreambleOptions[0].Namespace = "com.other.plugin"
			m.Contributes.PreambleOptions[0].ID = "com.other.plugin.drop-caps"
		}, "contributes.preambleOptions[0].namespace: must be the plugin id"},
		{"option id outside namespace", func(m *plugins.PluginManifest) {
			m.Contributes.PreambleOptions[0].ID = "com.other.plugin.drop-caps"
		}, "contributes.preambleOptions[0]: solver: invalid preamble option"},
		{"option invalid weight", func(m *plugins.PluginManifest) {
			m.Contributes.PreambleOptions[0].Weight = 5
		}, "contributes.preambleOptions[0]: solver: invalid preamble option"},
		{"option duplicate", func(m *plugins.PluginManifest) {
			m.Contributes.PreambleOptions = append(m.Contributes.PreambleOptions, m.Contributes.PreambleOptions[0])
		}, "contributes.preambleOptions[1].id: duplicate"},

		// panels
		{"panel foreign", func(m *plugins.PluginManifest) { m.Contributes.Panels[0].ID = "cover" }, "contributes.panels[0].id: must be"},
		{"panel title", func(m *plugins.PluginManifest) { m.Contributes.Panels[0].Title = "" }, "contributes.panels[0].title: must not be empty"},
		{"panel duplicate", func(m *plugins.PluginManifest) {
			m.Contributes.Panels = append(m.Contributes.Panels, m.Contributes.Panels[0])
		}, "contributes.panels[1].id: duplicate"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := parseValid(t)
			tc.mut(&m)
			err := plugins.ValidateManifest(m)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			assertInvalid(t, err, tc.want)
		})
	}
}

func TestValidateManifest_WrapsUnderlyingErrors(t *testing.T) {
	t.Parallel()
	m := parseValid(t)
	m.Contributes.PropertySchemas[0].Control = "slider"
	m.Contributes.PreambleOptions[0].Weight = 5
	m.Contributes.ExportPresets[0].PageGeometry.TrimWidthMm = -1
	err := plugins.ValidateManifest(m)
	for _, target := range []error{plugins.ErrInvalidManifest, ast.ErrInvalidDescriptor, solver.ErrInvalidOption, workspace.ErrInvalidPageGeometry} {
		if !errors.Is(err, target) {
			t.Errorf("err does not wrap %v: %v", target, err)
		}
	}
}

func TestValidateManifest_ReportsEveryViolation(t *testing.T) {
	t.Parallel()
	m := parseValid(t)
	m.SchemaVersion = ""
	m.Version = "x"
	m.Pricing.Model = ""
	err := plugins.ValidateManifest(m)
	for _, want := range []string{"schemaVersion:", "version:", "pricing.model:"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in %v", want, err)
		}
	}
}

func TestValidateManifest_BadIDSkipsNamespaceChecks(t *testing.T) {
	t.Parallel()
	m := parseValid(t)
	m.ID = "Bad"
	err := plugins.ValidateManifest(m)
	assertInvalid(t, err, "id: must be reverse-DNS")
	if strings.Contains(err.Error(), "contributes.") {
		t.Fatalf("namespace errors should not cascade from a bad id: %v", err)
	}
}

func TestPluginPermission_IsKnown(t *testing.T) {
	t.Parallel()
	if got := len(plugins.KnownPermissions()); got != 6 {
		t.Fatalf("KnownPermissions has %d entries, want 6", got)
	}
	for _, p := range plugins.KnownPermissions() {
		if !p.IsKnown() {
			t.Errorf("%q not known", p)
		}
	}
	for _, p := range []plugins.PluginPermission{"", "workspace:*", "WORKSPACE:READ", "network:http"} {
		if p.IsKnown() {
			t.Errorf("%q should be unknown", p)
		}
	}
}

func TestParseManifest_ConcurrentUse(t *testing.T) {
	t.Parallel()
	raw := readFixture(t, "valid.json")
	done := make(chan error, 32)
	for range 32 {
		go func() {
			_, err := plugins.ParseManifest(raw)
			done <- err
		}()
	}
	for range 32 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
}
