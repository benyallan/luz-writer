package plugins_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/plugins"
)

// withBadTemplate returns the files of a package whose only fault is an option template that
// fails when it is run.
func withBadTemplate(t *testing.T) map[string][]byte {
	t.Helper()
	files := validFiles(t)
	var m map[string]any
	if err := json.Unmarshal(files[plugins.ManifestFile], &m); err != nil {
		t.Fatal(err)
	}
	c, _ := m["contributes"].(map[string]any)
	if c == nil {
		c = map[string]any{}
		m["contributes"] = c
	}
	c["preambleOptions"] = []any{map[string]any{
		"id": "org.example.minimal.x", "namespace": "org.example.minimal", "category": "page", "label": "X",
		"control": "toggle", "defaultValue": true, "weight": 500,
		"emitByEngine": map[string]any{"*": "{{.Value.Missing}}"},
	}}
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	files[plugins.ManifestFile] = b
	return files
}

// A package runs nothing before its signature is verified (LW-306).
func TestReadPackage_SignatureComesBeforeTheTemplates(t *testing.T) {
	t.Parallel()
	files := withBadTemplate(t)
	good, bad := sign(testKey, files), bytes.Repeat([]byte{1}, 64)

	if err := mustReject(t, buildZip(t, entriesOf(files, good)), trustTestKey()); !errors.Is(err, plugins.ErrInvalidManifest) || !strings.Contains(err.Error(), "Missing") {
		t.Fatalf("signed package: %v, want the failure of its template", err)
	}
	for name, tc := range map[string]struct {
		sig   []byte
		trust mapTrust
	}{"bad signature": {bad, trustTestKey()}, "unknown key": {good, mapTrust{}}} {
		if err := mustReject(t, buildZip(t, entriesOf(files, tc.sig)), tc.trust); errors.Is(err, plugins.ErrInvalidManifest) {
			t.Errorf("%s: %v: the template was run", name, err)
		}
	}
}
