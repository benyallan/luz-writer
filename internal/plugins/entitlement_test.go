package plugins_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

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
}

func (f *fakeLicenses) Validate(_ context.Context, id, token string) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, id+" "+token)
	return f.until, f.err
}

func (f *fakeLicenses) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func newEntitlements(t *testing.T, dir string) (*plugins.EntitlementManager, *fakeLicenses) {
	t.Helper()
	f := &fakeLicenses{now: licenseDay0}
	m, err := plugins.NewEntitlementManager(dir, f, f.clock)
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
	st, err := m.Activate(context.Background(), id, "tok-1")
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

	m, _ = plugins.NewEntitlementManager(dir, f, f.clock) // after a restart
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
	if len(f.calls) != 1 || f.calls[0] != paidID+" tok-1" {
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
	if _, err := m.Activate(context.Background(), other, "tok"); !errors.Is(err, plugins.ErrLicenseRequired) {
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
	rejected := errors.New("rejected")
	f.err = rejected
	st, err := m.Activate(context.Background(), paidID, "bad")
	if !errors.Is(err, rejected) || st.Licensed || st.Reason == "" {
		t.Errorf("Activate = %+v, %v", st, err)
	}
	if strings.Contains(err.Error(), "bad") {
		t.Errorf("the error shows the token: %v", err)
	}
	for _, bad := range []struct{ id, token string }{{paidID, " "}, {"../x", "tok"}, {"", "tok"}} {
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
	if _, err := m.Activate(context.Background(), paidID, "bad"); err == nil {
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
		`{"schemaVersion":"9.0.0","pluginId":"com.example.paid","token":"x","lastValidatedAt":"2026-03-01T12:00:00Z"}`,
		`{"schemaVersion":"1.0.0","pluginId":"com.example.paid","token":"x"}`,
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
	if st, err := m.Activate(context.Background(), paidID, "tok"); err == nil || st.Licensed {
		t.Errorf("Activate = %+v, %v, want the failed save", st, err)
	}
}

func TestEntitlement_NilValidator(t *testing.T) {
	t.Parallel()
	if _, err := plugins.NewEntitlementManager(t.TempDir(), nil, nil); err == nil {
		t.Error("a nil Validator was accepted")
	}
}

func TestEntitlement_Concurrent(t *testing.T) {
	t.Parallel()
	m, _ := newEntitlements(t, t.TempDir())
	activate(t, m, paidID)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := m.Activate(context.Background(), paidID, "tok"); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() { wantLicense(t, m, paidID, paid(30), "") })
	}
	wg.Wait()
}
