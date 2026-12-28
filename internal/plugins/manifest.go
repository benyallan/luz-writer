package plugins

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/exporter"
)

// ManifestSchemaVersion is the only plugin.json schemaVersion accepted
// (STATE:PRE-PROD).
const ManifestSchemaVersion = "1.0.0"

// DefaultOfflineGraceDays is the offline license grace period applied when
// pricing.offlineGraceDays is absent (references/05 §SOURCES & LICENSES).
const DefaultOfflineGraceDays = 30

// ErrInvalidManifest is wrapped by every ParseManifest and ValidateManifest
// failure. Bridges map it to ERR_VALIDATION_FAILED.
var ErrInvalidManifest = errors.New("invalid plugin manifest")

// PluginPermission is one capability a plugin asks the user to approve
// (references/05 §PERMISSIONS).
type PluginPermission string

// The six known plugin permissions.
const (
	PermWorkspaceRead     PluginPermission = "workspace:read"
	PermWorkspaceAnnotate PluginPermission = "workspace:annotate"
	PermWorkspaceMetadata PluginPermission = "workspace:metadata"
	PermBuildPostprocess  PluginPermission = "build:postprocess"
	PermFSExportWrite     PluginPermission = "fs:export-write"
	PermNetworkHTTPS      PluginPermission = "network:https"
)

// KnownPermissions lists every valid PluginPermission in contract order.
func KnownPermissions() []PluginPermission {
	return []PluginPermission{
		PermWorkspaceRead, PermWorkspaceAnnotate, PermWorkspaceMetadata,
		PermBuildPostprocess, PermFSExportWrite, PermNetworkHTTPS,
	}
}

// IsKnown reports whether p is one of the six known permissions.
func (p PluginPermission) IsKnown() bool {
	for _, k := range KnownPermissions() {
		if p == k {
			return true
		}
	}
	return false
}

// Pricing models.
const (
	PricingFree     = "free"
	PricingPaid     = "paid"
	PricingFreemium = "freemium"
)

// PluginManifest is the typed form of a plugin's plugin.json
// (references/05 §plugin.json).
type PluginManifest struct {
	SchemaVersion string             `json:"schemaVersion"`
	ID            string             `json:"id"`
	Name          string             `json:"name"`
	Version       string             `json:"version"`
	Description   string             `json:"description"`
	Publisher     Publisher          `json:"publisher"`
	Pricing       Pricing            `json:"pricing"`
	Permissions   []PluginPermission `json:"permissions"`
	Contributes   Contributions      `json:"contributes"`
	Entrypoints   Entrypoints        `json:"entrypoints"`
}

// Publisher identifies who signed the plugin. PublicKeyFingerprint is
// "sha256:" followed by 64 lowercase hex digits; LW-062 looks the Ed25519
// key up by it.
type Publisher struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	PublicKeyFingerprint string `json:"publicKeyFingerprint"`
}

// Pricing says how the plugin is licensed. OfflineGraceDays defaults to
// DefaultOfflineGraceDays when absent or zero.
type Pricing struct {
	Model            string `json:"model"` // free|paid|freemium
	SKU              string `json:"sku,omitempty"`
	OfflineGraceDays int    `json:"offlineGraceDays"`
}

// Contributions are the typed extension-point contributions of a plugin
// (EP-02, EP-03 and panels).
//
// StructuralRoles carries no target (D-30): each plugin role is valid both
// as BlockAttrs.role and as semanticSpan.role, and the D-27 span-role select
// lists all of them.
type Contributions struct {
	ExportPresets   []workspace.ExportProfile `json:"exportPresets"`
	StructuralRoles []string                  `json:"structuralRoles"`
	PropertySchemas []ast.PropertyDescriptor  `json:"propertySchemas"`
	PreambleOptions []solver.PreambleOption   `json:"preambleOptions"`
	Panels          []PanelContribution       `json:"panels"`
}

// PanelContribution declares one plugin panel rendered from the frontend
// entrypoint inside a sandboxed iframe (D-29). ID is "<pluginId>.<segment>"
// and becomes the targetId of a WorkspaceTab of kind "plugin-panel"; Title
// is non-empty; a non-empty panels list requires entrypoints.frontend.
type PanelContribution struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Entrypoints are package-relative paths of the plugin code. Both are
// optional.
type Entrypoints struct {
	Backend  string `json:"backend,omitempty"`
	Frontend string `json:"frontend,omitempty"`
}

// ParseManifest decodes plugin.json strictly, applies defaults
// (pricing.offlineGraceDays) and validates the result with ValidateManifest.
// Unknown fields, trailing data, duplicate object keys and keys that match a
// field only when case is ignored are rejected, so that Go and JSON.parse
// read the same manifest, and so is a manifest of more than MaxManifestSize
// bytes. Every failure wraps ErrInvalidManifest.
func ParseManifest(b []byte) (PluginManifest, error) {
	m, err := decodeManifest(b)
	if err != nil {
		return PluginManifest{}, err
	}
	if err := ValidateManifest(m); err != nil {
		return PluginManifest{}, err
	}
	return m, nil
}

// decodeManifest is ParseManifest without ValidateManifest, which renders the templates of the
// preamble options: nothing in b is run or checked here.
func decodeManifest(b []byte) (PluginManifest, error) {
	if len(b) > MaxManifestSize {
		return PluginManifest{}, fmt.Errorf("%w: %s has %d bytes, limit is %d", ErrInvalidManifest, ManifestFile, len(b), MaxManifestSize)
	}
	// The raw value is read first: it is then known to be well formed and nested no deeper than
	// encoding/json allows, which bounds the recursion of keyChecker.
	var raw json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(&raw); err != nil {
		return PluginManifest{}, fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return PluginManifest{}, fmt.Errorf("%w: unexpected data after the manifest object", ErrInvalidManifest)
	}
	var m PluginManifest
	if err := checkKeys(raw, reflect.TypeOf(m)); err != nil {
		return PluginManifest{}, fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return PluginManifest{}, fmt.Errorf("%w: %w", ErrInvalidManifest, err)
	}
	if m.Pricing.OfflineGraceDays == 0 {
		m.Pricing.OfflineGraceDays = DefaultOfflineGraceDays
	}
	return m, nil
}

// checkKeys reads the JSON value b and fails on an object key that has more than one reading:
// encoding/json lets the last duplicate win and matches field names without regard to case,
// JSON.parse only does the former. t is the Go type the value is decoded into.
func checkKeys(b []byte, t reflect.Type) error {
	c := keyChecker{dec: json.NewDecoder(bytes.NewReader(b))}
	return c.value(t)
}

// keyChecker walks one JSON value. at is the JSON path of the current value, one stack for the
// whole walk: a hostile manifest can hold a long key above thousands of levels, or thousands of
// values below them, so the path is neither copied per value nor written out before an error.
type keyChecker struct {
	dec *json.Decoder
	at  []pathStep
}

// pathStep is an object key, or a list index when key is nil.
type pathStep struct {
	key   *string
	index int
}

// value reads the next value. t is nil when it has no fields to compare with (free-form data, an
// unknown field); duplicates are rejected there too.
func (c *keyChecker) value(t reflect.Type) error {
	tok, err := c.dec.Token()
	if err != nil {
		return err
	}
	if tok != json.Delim('[') && tok != json.Delim('{') {
		return nil
	}
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	kind := reflect.Invalid
	if t != nil {
		kind = t.Kind()
	}
	top := len(c.at)
	c.at = append(c.at, pathStep{})
	if tok == json.Delim('[') {
		var elem reflect.Type
		if kind == reflect.Slice {
			elem = t.Elem()
		}
		for i := 0; c.dec.More(); i++ {
			c.at[top] = pathStep{index: i}
			if err := c.value(elem); err != nil {
				return err
			}
		}
	} else {
		var fields map[string]reflect.Type
		if kind == reflect.Struct {
			fields = jsonFields(t)
		}
		seen := map[string]bool{}
		for c.dec.More() {
			tok, err := c.dec.Token()
			if err != nil {
				return err
			}
			key, _ := tok.(string) // an object key is always a string
			c.at[top] = pathStep{key: &key}
			if seen[key] {
				return fmt.Errorf("%s: duplicate key", c.path())
			}
			seen[key] = true
			child, known := fields[key]
			if !known {
				for name := range fields {
					if strings.EqualFold(name, key) {
						return fmt.Errorf("%s: key must be written %q", c.path(), name)
					}
				}
			}
			if kind == reflect.Map {
				child = t.Elem()
			}
			if err := c.value(child); err != nil {
				return err
			}
		}
	}
	c.at = c.at[:top]
	_, err = c.dec.Token() // the closing bracket
	return err
}

func (c *keyChecker) path() string {
	var b strings.Builder
	for i, s := range c.at {
		switch {
		case s.key == nil:
			fmt.Fprintf(&b, "[%d]", s.index)
		case i == 0:
			b.WriteString(*s.key)
		default:
			b.WriteString("." + *s.key)
		}
	}
	return b.String()
}

// jsonFields maps the JSON name of each field of the struct type t to its type.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type, t.NumField())
	for f := range t.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		fields[name] = f.Type
	}
	return fields
}

// ValidateManifest checks every rule of plugin.json and returns all
// violations joined; each one wraps ErrInvalidManifest and starts with the
// JSON path of the offending field.
//
// Rules:
//   - schemaVersion is "1.0.0";
//   - id is a reverse-DNS plugin id (D-25): two or more dot-separated
//     segments of [a-z0-9-]+;
//   - name and description are non-empty; version is SemVer 2.0.0;
//   - publisher id and name are non-empty, publicKeyFingerprint is
//     "sha256:<64 lowercase hex>";
//   - pricing.model is free|paid|freemium, offlineGraceDays is positive;
//   - permissions are among the six known ones, without duplicates;
//   - entrypoints are clean relative slash paths: not blank, no "..", no
//     absolute path, no backslash, no drive letter;
//   - every contribution lives in the plugin namespace: export preset ids,
//     structural roles and panel ids are "<id>.<name>" with name a single
//     [a-z0-9-]+ segment; property schemas and preamble options have
//     namespace == id and pass ast.ValidateDescriptor and
//     solver.ValidateOption; ids are unique within their list;
//   - export presets have a name, a known targetFormat, a solver or
//     plugin_preset preamble source and, for TeX formats, a valid page
//     geometry (D-23), an outputPattern that exporter.ValidateOutputPattern
//     accepts, preambleValues keyed by well-formed option ids, and
//     pluginData of the plugin itself only;
//   - panels have a non-empty title and need entrypoints.frontend (D-29).
func ValidateManifest(m PluginManifest) error {
	v := &manifestValidator{}
	v.check(m)
	return errors.Join(v.errs...)
}

type manifestValidator struct {
	errs []error
}

func (v *manifestValidator) add(path, format string, args ...any) {
	v.errs = append(v.errs, fmt.Errorf("%w: %s: %s", ErrInvalidManifest, path, fmt.Sprintf(format, args...)))
}

func (v *manifestValidator) wrap(path string, err error) {
	v.errs = append(v.errs, fmt.Errorf("%w: %s: %w", ErrInvalidManifest, path, err))
}

func (v *manifestValidator) check(m PluginManifest) {
	if m.SchemaVersion != ManifestSchemaVersion {
		v.add("schemaVersion", "must be %q, got %q", ManifestSchemaVersion, m.SchemaVersion)
	}
	idOK := validPluginID(m.ID)
	if !idOK {
		v.add("id", "must be reverse-DNS (two or more dot-separated [a-z0-9-]+ segments), got %q", m.ID)
	}
	if strings.TrimSpace(m.Name) == "" {
		v.add("name", "must not be empty")
	}
	if !semverRe.MatchString(m.Version) {
		v.add("version", "must be SemVer 2.0.0, got %q", m.Version)
	}
	if strings.TrimSpace(m.Description) == "" {
		v.add("description", "must not be empty")
	}
	v.checkPublisher(m.Publisher)
	v.checkPricing(m.Pricing)
	v.checkPermissions(m.Permissions)
	v.checkEntrypoint("entrypoints.backend", m.Entrypoints.Backend)
	v.checkEntrypoint("entrypoints.frontend", m.Entrypoints.Frontend)
	if len(m.Contributes.Panels) > 0 && m.Entrypoints.Frontend == "" {
		v.add("entrypoints.frontend", "must be set when contributes.panels is not empty")
	}
	// Namespace ownership needs a valid id; the id error above suffices.
	if idOK {
		v.checkContributions(m.ID, m.Contributes)
	}
}

func (v *manifestValidator) checkPublisher(p Publisher) {
	if strings.TrimSpace(p.ID) == "" {
		v.add("publisher.id", "must not be empty")
	}
	if strings.TrimSpace(p.Name) == "" {
		v.add("publisher.name", "must not be empty")
	}
	if !fingerprintRe.MatchString(p.PublicKeyFingerprint) {
		v.add("publisher.publicKeyFingerprint", "must be \"sha256:\" followed by 64 lowercase hex digits, got %q", p.PublicKeyFingerprint)
	}
}

func (v *manifestValidator) checkPricing(p Pricing) {
	switch p.Model {
	case PricingFree, PricingPaid, PricingFreemium:
	default:
		v.add("pricing.model", "must be %q, %q or %q, got %q", PricingFree, PricingPaid, PricingFreemium, p.Model)
	}
	if p.OfflineGraceDays <= 0 {
		v.add("pricing.offlineGraceDays", "must be positive, got %d", p.OfflineGraceDays)
	}
}

func (v *manifestValidator) checkPermissions(perms []PluginPermission) {
	seen := map[PluginPermission]bool{}
	for i, p := range perms {
		path := fmt.Sprintf("permissions[%d]", i)
		switch {
		case !p.IsKnown():
			v.add(path, "unknown permission %q", p)
		case seen[p]:
			v.add(path, "duplicate permission %q", p)
		}
		seen[p] = true
	}
}

// checkEntrypoint rejects any entrypoint that could leave the package root
// once joined to it. An empty value means "absent".
func (v *manifestValidator) checkEntrypoint(field, p string) {
	if p == "" {
		return
	}
	switch {
	case strings.TrimSpace(p) == "":
		v.add(field, "must not be blank, got %q", p)
	case strings.ContainsRune(p, '\\'):
		v.add(field, "must use forward slashes, got %q", p)
	case strings.HasPrefix(p, "/") || driveLetterRe.MatchString(p):
		v.add(field, "must be relative, got %q", p)
	case strings.ContainsRune(p, 0):
		v.add(field, "must not contain NUL")
	case hasDotDot(p):
		v.add(field, "must not contain \"..\", got %q", p)
	case path.Clean(p) != p || p == ".":
		v.add(field, "must be a clean relative file path, got %q", p)
	}
}

func hasDotDot(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func (v *manifestValidator) checkContributions(id string, c Contributions) {
	presetIDs := map[string]string{}
	for i, p := range c.ExportPresets {
		v.checkPreset(fmt.Sprintf("contributes.exportPresets[%d]", i), id, p, presetIDs)
	}

	roles := map[string]string{}
	for i, r := range c.StructuralRoles {
		path := fmt.Sprintf("contributes.structuralRoles[%d]", i)
		v.checkOwnedID(path, id, r, roles)
	}

	type descKey struct{ target, key string }
	descs := map[descKey]string{}
	for i, d := range c.PropertySchemas {
		path := fmt.Sprintf("contributes.propertySchemas[%d]", i)
		if d.Namespace != id {
			v.add(path+".namespace", "must be the plugin id %q, got %q", id, d.Namespace)
		}
		if err := ast.ValidateDescriptor(d); err != nil {
			v.wrap(path, err)
		}
		k := descKey{d.Target, d.Key}
		if first, dup := descs[k]; dup {
			v.add(path+".key", "duplicate %s property %q, already declared at %s", d.Target, d.Key, first)
		} else {
			descs[k] = path
		}
	}

	opts := map[string]string{}
	for i, o := range c.PreambleOptions {
		path := fmt.Sprintf("contributes.preambleOptions[%d]", i)
		if o.Namespace != id {
			v.add(path+".namespace", "must be the plugin id %q, got %q", id, o.Namespace)
		}
		if err := solver.ValidateOption(o); err != nil {
			v.wrap(path, err)
		}
		if first, dup := opts[o.ID]; dup {
			v.add(path+".id", "duplicate id %q, already used at %s", o.ID, first)
		} else {
			opts[o.ID] = path
		}
	}

	panels := map[string]string{}
	for i, p := range c.Panels {
		path := fmt.Sprintf("contributes.panels[%d]", i)
		v.checkOwnedID(path+".id", id, p.ID, panels)
		if strings.TrimSpace(p.Title) == "" {
			v.add(path+".title", "must not be empty")
		}
	}
}

func (v *manifestValidator) checkPreset(path, pluginID string, p workspace.ExportProfile, seen map[string]string) {
	v.checkOwnedID(path+".id", pluginID, p.ID, seen)
	if strings.TrimSpace(p.Name) == "" {
		v.add(path+".name", "must not be empty")
	}
	switch p.TargetFormat {
	case workspace.FormatPDF, workspace.FormatEPUB, workspace.FormatTexBundle:
	default:
		v.add(path+".targetFormat", "must be %q, %q or %q, got %q",
			workspace.FormatPDF, workspace.FormatEPUB, workspace.FormatTexBundle, p.TargetFormat)
	}
	// A preset cannot point at a project file: custom_file presets and a
	// customPreamblePath are rejected.
	switch p.PreambleSource {
	case workspace.PreambleSourceSolver, workspace.PreambleSourcePluginPreset:
	default:
		v.add(path+".preambleSource", "must be %q or %q, got %q",
			workspace.PreambleSourceSolver, workspace.PreambleSourcePluginPreset, p.PreambleSource)
	}
	if p.CustomPreamblePath != "" {
		v.add(path+".customPreamblePath", "must be empty in a plugin preset")
	}
	if p.UsesTeX() {
		if err := p.PageGeometry.Validate(); err != nil {
			v.wrap(path+".pageGeometry", err)
		}
	}
	if err := exporter.ValidateOutputPattern(p.OutputPattern, p.TargetFormat); err != nil {
		v.wrap(path+".outputPattern", err)
	}
	// Whether the options exist is seen when the preset is cloned: they may be of another plugin.
	for _, id := range slices.Sorted(maps.Keys(p.PreambleValues)) {
		if !solver.ValidOptionID(id) {
			v.add(path+".preambleValues", "%q is not an option id (<namespace>.<name>)", id)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(p.PluginData)) {
		if id != pluginID {
			v.add(path+".pluginData", "must only hold data of the plugin itself, %q, got %q", pluginID, id)
		}
	}
}

// checkOwnedID requires s to be "<pluginID>.<name>" with name one
// [a-z0-9-]+ segment, and unique among seen.
func (v *manifestValidator) checkOwnedID(path, pluginID, s string, seen map[string]string) {
	name, ok := strings.CutPrefix(s, pluginID+".")
	if !ok || !validSegment(name) {
		v.add(path, "must be %q followed by one [a-z0-9-]+ segment, got %q", pluginID+".", s)
		return
	}
	if first, dup := seen[s]; dup {
		v.add(path, "duplicate %q, already used at %s", s, first)
		return
	}
	seen[s] = path
}

// validPluginID applies D-25: two or more dot-separated segments, each a
// non-empty run of [a-z0-9-].
//
// TODO(LW-135): replace with the shared reverse-DNS validator once ast and
// solver are unified; this local copy only exists to avoid exporting or
// changing either package here.
func validPluginID(id string) bool {
	segs := strings.Split(id, ".")
	if len(segs) < 2 {
		return false
	}
	for _, s := range segs {
		if !validSegment(s) {
			return false
		}
	}
	return true
}

// validSegment reports whether s is a non-empty run of [a-z0-9-].
func validSegment(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
		default:
			return false
		}
	}
	return true
}

var (
	// semverRe is the official SemVer 2.0.0 regular expression.
	semverRe = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)` +
		`(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?` +
		`(?:\+([0-9a-zA-Z-]+(?:\.[0-9a-zA-Z-]+)*))?$`)
	fingerprintRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	driveLetterRe = regexp.MustCompile(`^[A-Za-z]:`)
)
