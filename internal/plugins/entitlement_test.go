package plugins_test

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"aidanwoods.dev/go-paseto"

	"github.com/benyallan/luz-writer/internal/plugins"
)

const paidID = "com.example.paid"

var licenseDay0 = time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

// fakeLicenses is a license server and a clock.
type fakeLicenses struct {
	mu    sync.Mutex
	now   time.Time
	until time.Time
	err   error
	calls []string
	// during runs while the server answers, without the lock.
	during func()
}

func (f *fakeLicenses) Validate(_ context.Context, id, token string) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, id+" "+token)
	if during := f.during; during != nil {
		f.during = nil
		f.mu.Unlock()
		during()
		f.mu.Lock()
	}
	return f.until, f.err
}

func (f *fakeLicenses) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

// licenseKey signs the test licenses. The seed is public: it is no secret.
var licenseKey = ed25519.NewKeyFromSeed([]byte("luz-writer test license key seed"))

var licensePub = licenseKey.Public().(ed25519.PublicKey)

// licenseEnd is the exp of licenseToken.
var licenseEnd = licenseDay0.AddDate(20, 0, 0)

// signLicense signs claims, without the empty ones.
func signLicense(key ed25519.PrivateKey, claims map[string]string) string {
	sk, err := paseto.NewV4AsymmetricSecretKeyFromEd25519(key)
	if err != nil {
		panic(err)
	}
	tok := paseto.NewToken()
	for k, v := range claims {
		if v != "" {
			tok.SetString(k, v)
		}
	}
	return tok.V4Sign(sk, nil)
}

func licenseClaims(id string, iat, exp time.Time) map[string]string {
	return map[string]string{"sub": id, "iat": iat.Format(time.RFC3339), "exp": exp.Format(time.RFC3339)}
}

func licenseToken(id string) string {
	return signLicense(licenseKey, licenseClaims(id, licenseDay0, licenseEnd))
}

func newEntitlements(t *testing.T, dir string) (*plugins.EntitlementManager, *fakeLicenses) {
	t.Helper()
	f := &fakeLicenses{now: licenseDay0}
	m, err := plugins.NewEntitlementManager(dir, licensePub, f, f.clock)
	if err != nil {
		t.Fatal(err)
	}
	return m, f
}

func paid(days int) plugins.Pricing {
	return plugins.Pricing{Model: plugins.PricingPaid, OfflineGraceDays: days}
}

func activate(t *testing.T, m *plugins.EntitlementManager, id string) plugins.EntitlementStatus {
	t.Helper()
	st, err := m.Activate(context.Background(), id, licenseToken(id))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func licensePath(dir, id string) string { return filepath.Join(dir, "licenses", id+".json") }

// wantLicense checks Check: licensed, or refused with a reason that
// contains why.
func wantLicense(t *testing.T, m *plugins.EntitlementManager, id string, p plugins.Pricing, why string) plugins.EntitlementStatus {
	t.Helper()
	st, err := m.Check(id, p)
	if st.PluginID != id {
		t.Errorf("PluginID = %q, want %q", st.PluginID, id)
	}
	if why == "" {
		if err != nil || !st.Licensed || st.Reason != "" {
			t.Errorf("Check(%s) = %+v, %v, want licensed", id, st, err)
		}
	} else if !errors.Is(err, plugins.ErrLicenseRequired) || st.Licensed || !strings.Contains(st.Reason, why) {
		t.Errorf("Check(%s) = %+v, %v, want refused: %s", id, st, err, why)
	}
	return st
}

func TestEntitlement_OfflineGrace(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, f := newEntitlements(t, dir)
	wantLicense(t, m, paidID, paid(30), "no license")
	st := activate(t, m, paidID)
	if !st.Licensed || !st.LastValidatedAt.Equal(licenseDay0) || !st.GraceEndsAt.Equal(licenseDay0.AddDate(0, 0, 30)) {
		t.Errorf("Activate = %+v", st)
	}

	m, _ = plugins.NewEntitlementManager(dir, licensePub, f, f.clock) // after a restart
	freemium := plugins.Pricing{Model: plugins.PricingFreemium, OfflineGraceDays: 30}
	for _, tc := range []struct {
		at      time.Duration
		pricing plugins.Pricing
		why     string
	}{
		{0, paid(30), ""},
		{30 * 24 * time.Hour, paid(30), ""},
		{30*24*time.Hour + time.Nanosecond, paid(30), "offline period ended"},
		{31 * 24 * time.Hour, paid(30), "offline period ended"},
		{31 * 24 * time.Hour, freemium, "offline period ended"},
		{7 * 24 * time.Hour, paid(7), ""},
		{8 * 24 * time.Hour, paid(7), "offline period ended"},
		{30 * 24 * time.Hour, paid(0), ""},
		{31 * 24 * time.Hour, paid(-1), "offline period ended"},
		{3650 * 24 * time.Hour, paid(1 << 40), ""},
		{3651 * 24 * time.Hour, paid(1 << 40), "offline period ended"},
	} {
		f.now = licenseDay0.Add(tc.at)
		st := wantLicense(t, m, paidID, tc.pricing, tc.why)
		if _, err := json.Marshal(st); err != nil {
			t.Error(err)
		}
	}
	if len(f.calls) != 1 || f.calls[0] != paidID+" "+licenseToken(paidID) {
		t.Errorf("validator calls = %q, want only the activation", f.calls)
	}

	activate(t, m, paidID) // renews from the current day
	wantLicense(t, m, paidID, paid(30), "")
}

func TestEntitlement_LicenseEnd(t *testing.T) {
	t.Parallel()
	m, f := newEntitlements(t, t.TempDir())
	f.until = licenseDay0.AddDate(0, 0, 10)
	if st := activate(t, m, paidID); !st.GraceEndsAt.Equal(f.until) {
		t.Errorf("GraceEndsAt = %v, want the end of the license", st.GraceEndsAt)
	}
	f.now = f.until
	wantLicense(t, m, paidID, paid(30), "")
	f.now = f.until.Add(time.Second)
	wantLicense(t, m, paidID, paid(30), "license ended")
	wantLicense(t, m, paidID, paid(5), "offline period ended")

	// A token whose license has ended does not replace anything.
	other := "com.example.other"
	if _, err := m.Activate(context.Background(), other, licenseToken(other)); !errors.Is(err, plugins.ErrLicenseRequired) {
		t.Errorf("Activate of an ended license = %v", err)
	}
	wantLicense(t, m, other, paid(30), "no license")
}

func TestEntitlement_FreeIsAlwaysLicensed(t *testing.T) {
	t.Parallel()
	m, f := newEntitlements(t, filepath.Join(t.TempDir(), "absent"))
	wantLicense(t, m, paidID, plugins.Pricing{Model: plugins.PricingFree}, "")
	wantLicense(t, m, paidID, plugins.Pricing{}, "no license") // an unknown model is not free
	if len(f.calls) != 0 {
		t.Errorf("validator calls = %q", f.calls)
	}
}

func TestEntitlement_RejectedToken(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, f := newEntitlements(t, dir)
	rejected := errors.New("POST /v1?t=" + licenseToken(paidID) + ": rejected")
	f.err = rejected
	st, err := m.Activate(context.Background(), paidID, licenseToken(paidID))
	if !errors.Is(err, rejected) || st.Licensed || st.Reason == "" {
		t.Errorf("Activate = %+v, %v", st, err)
	}
	if strings.Contains(err.Error(), licenseToken(paidID)) {
		t.Errorf("the error shows the token: %v", err)
	}
	for _, bad := range []struct{ id, token string }{{paidID, " "}, {"../x", licenseToken("../x")}, {"", licenseToken(paidID)}} {
		if _, err := m.Activate(context.Background(), bad.id, bad.token); err == nil {
			t.Errorf("Activate(%q, %q) succeeded", bad.id, bad.token)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "licenses")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused activation left a vault: %v", err)
	}
	if len(f.calls) != 1 {
		t.Errorf("validator calls = %q", f.calls)
	}

	// A rejected renewal keeps the license that is there.
	f.err = nil
	activate(t, m, paidID)
	f.err = rejected
	if _, err := m.Activate(context.Background(), paidID, licenseToken(paidID)); err == nil {
		t.Error("the renewal succeeded")
	}
	wantLicense(t, m, paidID, paid(30), "")
}

func TestEntitlement_VaultPermissions(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("no unix permissions")
	}
	dir := filepath.Join(t.TempDir(), "data")
	m, _ := newEntitlements(t, dir)
	activate(t, m, paidID)
	activate(t, m, paidID)
	for p, want := range map[string]os.FileMode{licensePath(dir, paidID): 0o600, filepath.Join(dir, "licenses"): 0o700} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s has mode %o, want %o", p, fi.Mode().Perm(), want)
		}
	}
}

// TestEntitlement_DamagedVault: a file that is not a license of the plugin
// gives no license, and a new activation repairs it.
func TestEntitlement_DamagedVault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, _ := newEntitlements(t, dir)
	other := "com.example.other"
	activate(t, m, other)
	stolen, err := os.ReadFile(licensePath(dir, other))
	if err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{
		"", "{", "[]", string(stolen),
		`{"schemaVersion":"9.0.0","pluginId":"com.example.paid","token":"` + licenseToken(paidID) + `","lastValidatedAt":"2026-03-01T12:00:00Z"}`,
		`{"schemaVersion":"1.0.0","pluginId":"com.example.paid","token":"` + licenseToken(paidID) + `"}`,
	} {
		if err := os.WriteFile(licensePath(dir, paidID), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		wantLicense(t, m, paidID, paid(30), "cannot be read")
	}
	activate(t, m, paidID)
	wantLicense(t, m, paidID, paid(30), "")
	wantLicense(t, m, "../licenses/"+paidID, paid(30), "invalid plugin id")
}

func TestEntitlement_FailedSave(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, _ := newEntitlements(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "licenses"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err := m.Activate(context.Background(), paidID, licenseToken(paidID)); err == nil || st.Licensed {
		t.Errorf("Activate = %+v, %v, want the failed save", st, err)
	}
}

func TestEntitlement_BadArguments(t *testing.T) {
	t.Parallel()
	if _, err := plugins.NewEntitlementManager(t.TempDir(), licensePub, nil, nil); err == nil {
		t.Error("a nil Validator was accepted")
	}
	if _, err := plugins.NewEntitlementManager(t.TempDir(), nil, &fakeLicenses{}, nil); err == nil {
		t.Error("a nil key was accepted")
	}
}

func TestEntitlement_Concurrent(t *testing.T) {
	t.Parallel()
	m, _ := newEntitlements(t, t.TempDir())
	activate(t, m, paidID)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := m.Activate(context.Background(), paidID, licenseToken(paidID)); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() {
			if _, err := m.Renew(context.Background(), paidID); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() { wantLicense(t, m, paidID, paid(30), "") })
	}
	wg.Wait()
}

// badTokens are tokens that are not a license of paidID, with a part of the
// error that each gives.
func badTokens() map[string]string {
	_, otherKey, _ := ed25519.GenerateKey(nil)
	good := licenseToken(paidID)
	without := func(claim string) string {
		c := licenseClaims(paidID, licenseDay0, licenseEnd)
		c[claim] = ""
		return signLicense(licenseKey, c)
	}
	bad := licenseClaims(paidID, licenseDay0, licenseEnd)
	bad["exp"] = "never"
	last := byte('A')
	if good[len(good)-10] == last {
		last = 'B'
	}
	var local paseto.V4SymmetricKey
	copy(local.ExportBytes(), licensePub)
	return map[string]string{
		"x":         "not signed",
		"a b":       "not signed",
		good + good: "not signed",
		good[:len(good)-10] + string(last) + good[len(good)-9:]:               "not signed",
		strings.Replace(good, "v4.", "v2.", 1):                                "not signed",
		strings.Replace(good, "public", "local", 1):                           "not signed",
		paseto.NewToken().V4Encrypt(local, nil):                               "not signed",
		signLicense(otherKey, licenseClaims(paidID, licenseDay0, licenseEnd)): "not signed",
		licenseToken("com.example.other"):                                     "another plugin",
		without("sub"):                                                        "another plugin",
		without("iat"):                                                        "no iat",
		without("exp"):                                                        "no exp",
		signLicense(licenseKey, bad):                                          "no exp",
		"v4.public." + strings.Repeat("A", 1<<20):                             "too long",
	}
}

func TestEntitlement_TokenIsVerified(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, f := newEntitlements(t, dir)
	for token, why := range badTokens() {
		short := token[:min(len(token), 40)]
		st, err := m.Activate(context.Background(), paidID, token)
		if !errors.Is(err, plugins.ErrLicenseRequired) || !strings.Contains(err.Error(), why) || st.Licensed || st.Reason == "" {
			t.Errorf("Activate(%.40s) = %+v, %v, want %q", short, st, err, why)
		}
		if len(token) > 3 && strings.Contains(err.Error(), short) {
			t.Errorf("the error shows the token: %.200v", err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "licenses")); !errors.Is(err, os.ErrNotExist) || len(f.calls) != 0 {
		t.Errorf("a refused token left a vault (%v) or reached the validator (%d calls)", err, len(f.calls))
	}

	// The same tokens written in the vault by hand.
	activate(t, m, paidID)
	for token, why := range badTokens() {
		editVault(t, dir, map[string]any{"token": token})
		want := "not a valid license"
		if why == "too long" {
			want = "" // the file is then too large to read
		}
		st, err := m.Check(paidID, paid(30))
		if !errors.Is(err, plugins.ErrLicenseRequired) || st.Licensed || !strings.Contains(st.Reason, want) {
			t.Errorf("Check with %.40s = %+v, %v", token, st, err)
		}
		if _, err := m.Renew(context.Background(), paidID); !errors.Is(err, plugins.ErrLicenseRequired) {
			t.Errorf("Renew with %.40s = %v", token, err)
		}
	}
	editVault(t, dir, map[string]any{"token": licenseToken(paidID)})
	wantLicense(t, m, paidID, paid(30), "")

	// Spaces around a pasted token are dropped.
	if _, err := m.Activate(context.Background(), paidID, " "+licenseToken(paidID)+"\n"); err != nil {
		t.Error(err)
	}
}

// editVault changes fields of the license of paidID by hand.
func editVault(t *testing.T, dir string, fields map[string]any) {
	t.Helper()
	raw, err := os.ReadFile(licensePath(dir, paidID))
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		doc[k] = v
	}
	if raw, err = json.Marshal(doc); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(licensePath(dir, paidID), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestEntitlement_EditedVault: an edit of the times never moves the end that
// the token has, and a validation in the future gives no license.
func TestEntitlement_EditedVault(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, f := newEntitlements(t, dir)
	end := licenseDay0.AddDate(0, 0, 10)
	token := signLicense(licenseKey, licenseClaims(paidID, licenseDay0, end))
	if _, err := m.Activate(context.Background(), paidID, token); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{"2026-03-02T12:00:01Z", "2027-01-01T00:00:00Z", "9999-12-31T23:59:59-05:00"} {
		editVault(t, dir, map[string]any{"lastValidatedAt": at, "validUntil": "9999-01-01T00:00:00Z"})
		st := wantLicense(t, m, paidID, paid(30), "clock")
		if _, err := json.Marshal(st); err != nil {
			t.Errorf("%s: %v", at, err)
		}
	}
	editVault(t, dir, map[string]any{"lastValidatedAt": "2026-03-02T12:00:00Z"}) // the clocks may differ
	wantLicense(t, m, paidID, paid(30), "")

	f.now = end
	editVault(t, dir, map[string]any{"lastValidatedAt": end.Format(time.RFC3339)})
	if st := wantLicense(t, m, paidID, paid(30), ""); !st.GraceEndsAt.Equal(end) {
		t.Errorf("GraceEndsAt = %v, want the exp of the token", st.GraceEndsAt)
	}
	f.now = end.Add(time.Second)
	wantLicense(t, m, paidID, paid(30), "license ended")

	// The clock is set back to before the token was issued.
	f.now = licenseDay0.Add(-25 * time.Hour)
	editVault(t, dir, map[string]any{"lastValidatedAt": f.now.Format(time.RFC3339)})
	wantLicense(t, m, paidID, paid(30), "clock")
}

// TestEntitlement_DamagedTextIsNotShown: the token never gets into an error,
// also when it stands in the field of another type.
func TestEntitlement_DamagedTextIsNotShown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, _ := newEntitlements(t, dir)
	activate(t, m, paidID)
	editVault(t, dir, map[string]any{"lastValidatedAt": licenseToken(paidID)})
	st, err := m.Check(paidID, paid(30))
	if err == nil || strings.Contains(err.Error()+st.Reason, "v4.public") {
		t.Errorf("Check = %+v, %v", st, err)
	}
}

func TestEntitlement_Renew(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, f := newEntitlements(t, dir)
	renew := func() (plugins.EntitlementStatus, error) { return m.Renew(context.Background(), paidID) }
	if st, err := renew(); !errors.Is(err, plugins.ErrLicenseRequired) || st.Reason != "no license" {
		t.Errorf("Renew without a license = %+v, %v", st, err)
	}
	if _, err := m.Renew(context.Background(), "../x"); err == nil {
		t.Error("Renew accepted a bad id")
	}
	activate(t, m, paidID)

	f.now = licenseDay0.AddDate(0, 0, 40)
	wantLicense(t, m, paidID, paid(30), "offline period ended")
	st, err := renew()
	if err != nil || !st.Licensed || !st.LastValidatedAt.Equal(f.now) || f.calls[1] != f.calls[0] {
		t.Fatalf("Renew = %+v, %v; calls %q", st, err, f.calls)
	}
	f.now = f.now.AddDate(0, 0, 30)
	wantLicense(t, m, paidID, paid(30), "")

	// A failed renewal, or one of a license that has ended, changes nothing.
	before, _ := os.ReadFile(licensePath(dir, paidID))
	f.err = errors.New("offline " + licenseToken(paidID))
	if st, err := renew(); !errors.Is(err, f.err) || strings.Contains(err.Error(), "v4.public") || st.Licensed {
		t.Errorf("Renew offline = %+v, %v", st, err)
	}
	f.err, f.until = nil, licenseDay0
	if _, err := renew(); !errors.Is(err, plugins.ErrLicenseRequired) {
		t.Errorf("Renew of an ended license = %v", err)
	}
	if after, _ := os.ReadFile(licensePath(dir, paidID)); string(after) != string(before) {
		t.Errorf("the vault changed: %s", after)
	}
	wantLicense(t, m, paidID, paid(30), "")

	// A renewal repairs a validation time in the future.
	f.until = time.Time{}
	editVault(t, dir, map[string]any{"lastValidatedAt": "9999-01-01T00:00:00Z"})
	wantLicense(t, m, paidID, paid(30), "clock")
	if _, err := renew(); err != nil {
		t.Error(err)
	}
	wantLicense(t, m, paidID, paid(30), "")
}

// TestEntitlement_RenewKeepsNewerToken: a license activated while the server
// answers a renewal of the old one stays.
func TestEntitlement_RenewKeepsNewerToken(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	m, f := newEntitlements(t, dir)
	activate(t, m, paidID)
	newer := signLicense(licenseKey, licenseClaims(paidID, licenseDay0, licenseEnd.AddDate(1, 0, 0)))
	f.during = func() {
		if _, err := m.Activate(context.Background(), paidID, newer); err != nil {
			t.Error(err)
		}
	}
	if st, err := m.Renew(context.Background(), paidID); err == nil || st.Licensed {
		t.Errorf("Renew = %+v, %v, want an error", st, err)
	}
	raw, err := os.ReadFile(licensePath(dir, paidID))
	if err != nil || !strings.Contains(string(raw), newer) {
		t.Errorf("the newer license was lost: %s, %v", raw, err)
	}
}
