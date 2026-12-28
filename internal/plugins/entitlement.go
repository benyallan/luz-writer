package plugins

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
	"time"

	"aidanwoods.dev/go-paseto"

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
	// maxTokenLen is far above a real token and below maxStateFileBytes.
	maxTokenLen = 16 << 10
	// clockSkew is how far in the future a time of the license may be: the
	// clocks of the user and of the license server differ.
	clockSkew = 24 * time.Hour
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
// the license, or the zero time to use the one in the token. The token was
// already verified.
type Validator interface {
	Validate(ctx context.Context, pluginID, token string) (validUntil time.Time, err error)
}

// licenseDoc is <dataDir>/licenses/<pluginId>.json.
type licenseDoc struct {
	SchemaVersion   string    `json:"schemaVersion"`
	PluginID        string    `json:"pluginId"`
	Token           string    `json:"token"`
	LastValidatedAt time.Time `json:"lastValidatedAt"`
	ValidUntil      time.Time `json:"validUntil"` // zero: the end in Token
}

// licenseClaims is what the signed token says.
type licenseClaims struct{ issuedAt, expiresAt time.Time }

// EntitlementManager decides offline whether a paid or freemium plugin may
// run. A license validated online stays valid for the grace period of the
// plugin's manifest, but never past its own end. It is safe for concurrent
// use.
//
// The license is a PASETO v4.public token signed by the marketplace
// (ADR-0001, D-16), with the plugin id in `sub`, and `iat` and `exp`. Every
// Check verifies it, so an edited vault cannot give a license to another
// plugin or move its end. The time of the last validation is not signed: a
// user who edits it, or sets the clock back, extends the grace period, but
// not past `exp`.
type EntitlementManager struct {
	dataDir   string
	key       paseto.V4AsymmetricPublicKey
	validator Validator
	now       func() time.Time

	mu sync.Mutex // serialises the vault files
}

// NewEntitlementManager returns a manager whose vault is
// <dataDir>/licenses. key is the public key that licenses are signed with.
// now is the clock; nil means time.Now.
func NewEntitlementManager(dataDir string, key ed25519.PublicKey, v Validator, now func() time.Time) (*EntitlementManager, error) {
	if v == nil {
		return nil, errors.New("plugins: NewEntitlementManager: nil Validator")
	}
	pub, err := paseto.NewV4AsymmetricPublicKeyFromEd25519(key)
	if err != nil {
		return nil, fmt.Errorf("plugins: NewEntitlementManager: %w", err)
	}
	if now == nil {
		now = time.Now
	}
	return &EntitlementManager{dataDir: dataDir, key: pub, validator: v, now: now}, nil
}

// Activate verifies token, validates it online and keeps it in the vault.
// When the token is not a license of the plugin, is rejected, or its license
// has ended, Activate returns an error and the vault stays as it was.
//
// The GraceEndsAt it returns assumes DefaultOfflineGraceDays: only Check
// knows the manifest of the plugin.
func (m *EntitlementManager) Activate(ctx context.Context, pluginID, token string) (EntitlementStatus, error) {
	st := EntitlementStatus{PluginID: pluginID}
	if !namespace.ValidPluginID(pluginID) {
		return st, fmt.Errorf("plugins: activate: invalid plugin id %q", pluginID)
	}
	token = strings.TrimSpace(token)
	if token == "" {
		st.Reason = "no license token"
		return st, fmt.Errorf("%w: %s: empty token", ErrLicenseRequired, pluginID)
	}
	return m.validate(ctx, pluginID, token, func() error { return nil })
}

// Renew validates the license in the vault online again, which starts a new
// grace period. On an error the license stays as it was, so the plugin runs
// until its grace period ends. GraceEndsAt is as in Activate.
func (m *EntitlementManager) Renew(ctx context.Context, pluginID string) (EntitlementStatus, error) {
	if !namespace.ValidPluginID(pluginID) {
		return EntitlementStatus{PluginID: pluginID}, fmt.Errorf("plugins: renew: invalid plugin id %q", pluginID)
	}
	doc, st, err := m.stored(pluginID)
	if err != nil {
		return st, err
	}
	return m.validate(ctx, pluginID, doc.Token, func() error {
		// An Activate with another token may have run in the meantime.
		if cur, err := m.load(pluginID); err != nil || cur.Token != doc.Token {
			return fmt.Errorf("plugins: renew %s: the license changed", pluginID)
		}
		return nil
	})
}

// validate verifies token, asks the validator about it and saves it as the
// license of pluginID, unless guard, called with m.mu held, fails.
func (m *EntitlementManager) validate(ctx context.Context, pluginID, token string, guard func() error) (EntitlementStatus, error) {
	st := EntitlementStatus{PluginID: pluginID}
	claims, err := m.verify(pluginID, token)
	if err != nil {
		st.Reason = reasonNotSigned
		return st, err
	}
	until, err := m.validator.Validate(ctx, pluginID, token)
	if err != nil {
		st.Reason = "the license could not be validated"
		return st, fmt.Errorf("plugins: validate the license of %s: %w", pluginID, withoutToken{err, token})
	}
	doc := licenseDoc{
		SchemaVersion: licenseSchema, PluginID: pluginID, Token: token,
		LastValidatedAt: m.now().UTC(), ValidUntil: until.UTC(),
	}
	st, err = m.status(doc, claims, DefaultOfflineGraceDays)
	if err != nil {
		return st, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err = guard(); err == nil {
		err = m.save(doc)
	}
	if err != nil {
		return EntitlementStatus{PluginID: pluginID, Reason: "the license could not be saved"}, err
	}
	return st, nil
}

const reasonNotSigned = "this is not a valid license of the plugin"

// verify checks the signature of token and that it is a license of pluginID.
// Its error never has a part of the token.
func (m *EntitlementManager) verify(pluginID, token string) (licenseClaims, error) {
	refuse := func(why string) (licenseClaims, error) {
		return licenseClaims{}, fmt.Errorf("%w: %s: %s", ErrLicenseRequired, pluginID, why)
	}
	if len(token) > maxTokenLen {
		return refuse("the token is too long")
	}
	// No parser rules: they use the system clock, not m.now.
	t, err := paseto.MakeParser(nil).ParseV4Public(m.key, token, nil)
	if err != nil {
		return refuse("the token is not signed with the license key")
	}
	if sub, err := t.GetSubject(); err != nil || sub != pluginID {
		return refuse("the token is for another plugin")
	}
	iat, err := t.GetIssuedAt()
	if err != nil {
		return refuse("the token has no iat")
	}
	exp, err := t.GetExpiration()
	if err != nil {
		return refuse("the token has no exp")
	}
	return licenseClaims{iat, exp}, nil
}

// withoutToken is an error of the Validator whose text does not show the
// token.
type withoutToken struct {
	err   error
	token string
}

func (e withoutToken) Error() string {
	return strings.ReplaceAll(e.err.Error(), e.token, "[token]")
}

func (e withoutToken) Unwrap() error { return e.err }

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
	doc, st, err := m.stored(pluginID)
	if err != nil {
		return st, err
	}
	claims, err := m.verify(pluginID, doc.Token)
	if err != nil {
		st.Reason = reasonNotSigned
		return st, err
	}
	return m.status(doc, claims, pricing.OfflineGraceDays)
}

// stored reads the license of pluginID. Its error wraps ErrLicenseRequired,
// and the status then says why.
func (m *EntitlementManager) stored(pluginID string) (licenseDoc, EntitlementStatus, error) {
	st := EntitlementStatus{PluginID: pluginID}
	m.mu.Lock()
	doc, err := m.load(pluginID)
	m.mu.Unlock()
	if errors.Is(err, fs.ErrNotExist) {
		st.Reason = "no license"
		return doc, st, fmt.Errorf("%w: %s has no license", ErrLicenseRequired, pluginID)
	}
	if err != nil {
		st.Reason = "the license file cannot be read"
		return doc, st, fmt.Errorf("%w: %s: %w", ErrLicenseRequired, pluginID, err)
	}
	return doc, st, nil
}

// status decides on doc, whose token says claims, at the current time.
func (m *EntitlementManager) status(doc licenseDoc, claims licenseClaims, graceDays int) (EntitlementStatus, error) {
	now := m.now()
	if limit := now.Add(clockSkew); doc.LastValidatedAt.After(limit) || claims.issuedAt.After(limit) {
		reason := "the computer's clock is before the last validation: correct it, or connect to validate the license again"
		return EntitlementStatus{PluginID: doc.PluginID, Reason: reason},
			fmt.Errorf("%w: %s: %s", ErrLicenseRequired, doc.PluginID, reason)
	}
	if graceDays <= 0 {
		graceDays = DefaultOfflineGraceDays
	}
	st := EntitlementStatus{
		PluginID:        doc.PluginID,
		LastValidatedAt: doc.LastValidatedAt,
		GraceEndsAt:     doc.LastValidatedAt.AddDate(0, 0, min(graceDays, maxGraceDays)),
	}
	reason := "the offline period ended: connect to validate the license again"
	end := claims.expiresAt.UTC()
	if !doc.ValidUntil.IsZero() && doc.ValidUntil.Before(end) {
		end = doc.ValidUntil
	}
	if end.Before(st.GraceEndsAt) {
		st.GraceEndsAt = end
		reason = "the license ended"
	}
	if now.After(st.GraceEndsAt) {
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
	// The error of Unmarshal is left out: it can show a part of the token.
	if json.Unmarshal(raw, &doc) != nil || doc.SchemaVersion != licenseSchema || doc.PluginID != pluginID || doc.LastValidatedAt.IsZero() {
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
