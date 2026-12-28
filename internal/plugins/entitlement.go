package plugins

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/domain/namespace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// ErrLicenseRequired: a paid or freemium plugin has no license that is
// valid now. Bridges map it to ERR_LICENSE_REQUIRED.
var ErrLicenseRequired = errors.New("plugins: license required")

const (
	licensesDir   = "licenses"
	licenseSchema = "1.0.0"
	// maxGraceDays keeps a manifest from asking for a grace period that
	// does not fit a JSON date.
	maxGraceDays = 3650
)

// EntitlementStatus says whether a plugin may run, and why not. The times
// are zero for a free plugin and for one without a license.
type EntitlementStatus struct {
	PluginID        string    `json:"pluginId"`
	Licensed        bool      `json:"licensed"`
	LastValidatedAt time.Time `json:"lastValidatedAt"`
	GraceEndsAt     time.Time `json:"graceEndsAt"`
	Reason          string    `json:"reason,omitempty"`
}

// Validator asks the license server about a token. validUntil is the end of
// the license, or the zero time when it has none. The token is opaque here:
// its format is for an ADR to decide (D-09).
type Validator interface {
	Validate(ctx context.Context, pluginID, token string) (validUntil time.Time, err error)
}

// licenseDoc is <dataDir>/licenses/<pluginId>.json.
type licenseDoc struct {
	SchemaVersion   string    `json:"schemaVersion"`
	PluginID        string    `json:"pluginId"`
	Token           string    `json:"token"`
	LastValidatedAt time.Time `json:"lastValidatedAt"`
	ValidUntil      time.Time `json:"validUntil"` // zero: no end
}

// EntitlementManager decides offline whether a paid or freemium plugin may
// run. A license validated online stays valid for the grace period of the
// plugin's manifest, but never past its own end. It is safe for concurrent
// use.
//
// The vault is not signed, so it does not stop a user who edits the file or
// sets the clock back; that needs the signed certificate of D-09.
type EntitlementManager struct {
	dataDir   string
	validator Validator
	now       func() time.Time

	mu sync.Mutex // serialises the vault files
}

// NewEntitlementManager returns a manager whose vault is
// <dataDir>/licenses. now is the clock; nil means time.Now.
func NewEntitlementManager(dataDir string, v Validator, now func() time.Time) (*EntitlementManager, error) {
	if v == nil {
		return nil, errors.New("plugins: NewEntitlementManager: nil Validator")
	}
	if now == nil {
		now = time.Now
	}
	return &EntitlementManager{dataDir: dataDir, validator: v, now: now}, nil
}

// Activate validates token online and keeps it in the vault. Activating
// again renews the license. When the token is rejected, or its license has
// ended, Activate returns an error and the vault stays as it was.
//
// The GraceEndsAt it returns assumes DefaultOfflineGraceDays: only Check
// knows the manifest of the plugin.
func (m *EntitlementManager) Activate(ctx context.Context, pluginID, token string) (EntitlementStatus, error) {
	st := EntitlementStatus{PluginID: pluginID}
	if !namespace.ValidPluginID(pluginID) {
		return st, fmt.Errorf("plugins: activate: invalid plugin id %q", pluginID)
	}
	if strings.TrimSpace(token) == "" {
		st.Reason = "no license token"
		return st, fmt.Errorf("%w: %s: empty token", ErrLicenseRequired, pluginID)
	}
	until, err := m.validator.Validate(ctx, pluginID, token)
	if err != nil {
		st.Reason = "the license could not be validated"
		return st, fmt.Errorf("plugins: activate %s: %w", pluginID, err)
	}
	doc := licenseDoc{
		SchemaVersion: licenseSchema, PluginID: pluginID, Token: token,
		LastValidatedAt: m.now().UTC(), ValidUntil: until.UTC(),
	}
	st, err = m.status(doc, DefaultOfflineGraceDays)
	if err != nil {
		return st, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.save(doc); err != nil {
		return EntitlementStatus{PluginID: pluginID, Reason: "the license could not be saved"}, err
	}
	return st, nil
}

// Check reports whether the plugin may run now, without the network. A free
// plugin always may. Any other needs a license in the vault that was
// validated at most pricing.OfflineGraceDays ago; without one the error
// wraps ErrLicenseRequired and Reason says why, in English. A vault file
// that cannot be read counts as no license.
func (m *EntitlementManager) Check(pluginID string, pricing Pricing) (EntitlementStatus, error) {
	st := EntitlementStatus{PluginID: pluginID}
	if pricing.Model == PricingFree {
		st.Licensed = true
		return st, nil
	}
	if !namespace.ValidPluginID(pluginID) {
		st.Reason = "invalid plugin id"
		return st, fmt.Errorf("%w: invalid plugin id %q", ErrLicenseRequired, pluginID)
	}
	m.mu.Lock()
	doc, err := m.load(pluginID)
	m.mu.Unlock()
	if errors.Is(err, fs.ErrNotExist) {
		st.Reason = "no license"
		return st, fmt.Errorf("%w: %s has no license", ErrLicenseRequired, pluginID)
	}
	if err != nil {
		st.Reason = "the license file cannot be read"
		return st, fmt.Errorf("%w: %s: %w", ErrLicenseRequired, pluginID, err)
	}
	return m.status(doc, pricing.OfflineGraceDays)
}

// status decides on doc at the current time.
func (m *EntitlementManager) status(doc licenseDoc, graceDays int) (EntitlementStatus, error) {
	if graceDays <= 0 {
		graceDays = DefaultOfflineGraceDays
	}
	st := EntitlementStatus{
		PluginID:        doc.PluginID,
		LastValidatedAt: doc.LastValidatedAt,
		GraceEndsAt:     doc.LastValidatedAt.AddDate(0, 0, min(graceDays, maxGraceDays)),
	}
	reason := "the offline period ended: connect to validate the license again"
	if !doc.ValidUntil.IsZero() && doc.ValidUntil.Before(st.GraceEndsAt) {
		st.GraceEndsAt = doc.ValidUntil
		reason = "the license ended"
	}
	if m.now().After(st.GraceEndsAt) {
		st.Reason = reason
		return st, fmt.Errorf("%w: %s: %s", ErrLicenseRequired, doc.PluginID, reason)
	}
	st.Licensed = true
	return st, nil
}

func licenseFile(pluginID string) string { return path.Join(licensesDir, pluginID+".json") }

// load reads the license of pluginID. The caller holds m.mu.
func (m *EntitlementManager) load(pluginID string) (licenseDoc, error) {
	root, err := os.OpenRoot(m.dataDir)
	if err != nil {
		return licenseDoc{}, err
	}
	defer root.Close()
	raw, err := readRootFile(root, licenseFile(pluginID))
	if err != nil {
		return licenseDoc{}, err
	}
	var doc licenseDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return licenseDoc{}, err
	}
	if doc.SchemaVersion != licenseSchema || doc.PluginID != pluginID || doc.LastValidatedAt.IsZero() {
		return licenseDoc{}, fmt.Errorf("plugins: not a license of %s", pluginID)
	}
	return doc, nil
}

// save writes doc atomically, readable only by the user. The caller holds
// m.mu.
func (m *EntitlementManager) save(doc licenseDoc) error {
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("plugins: save license: %w", err)
	}
	if err := os.MkdirAll(m.dataDir, pluginDirPerm); err != nil {
		return fmt.Errorf("plugins: save license: %w", err)
	}
	root, err := os.OpenRoot(m.dataDir)
	if err != nil {
		return fmt.Errorf("plugins: save license: %w", err)
	}
	defer root.Close()
	if err := root.Mkdir(licensesDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("plugins: save license: %w", err)
	}
	if err := fsutil.AtomicWriteFileInRoot(root, licenseFile(doc.PluginID), raw, 0o600); err != nil {
		return fmt.Errorf("plugins: save license: %w", err)
	}
	return nil
}
