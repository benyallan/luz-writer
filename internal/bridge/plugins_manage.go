package bridge

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/plugins"
	"github.com/benyallan/luz-writer/internal/plugins/marketplace"
)

// maxInstallTime ends a download that goes on, but too slowly to be of use.
const maxInstallTime = 15 * time.Minute

const installPluginDialogTitle = "Choose a Luz Writer plugin"

// Messages for the author.
const (
	msgNoPlugins     = "plugins are not available: Luz Writer may be open twice, or its plugin folder cannot be read"
	msgNoMarketplace = "this version of Luz Writer has no marketplace yet"
	msgNoLicenses    = "this version of Luz Writer cannot check licenses yet"
)

// Licenses decides whether a paid plugin may run. It is a *plugins.EntitlementManager.
type Licenses interface {
	Activate(ctx context.Context, pluginID, token string) (plugins.EntitlementStatus, error)
	Check(pluginID string, pricing plugins.Pricing) (plugins.EntitlementStatus, error)
}

// Marketplace finds and downloads plugins. It is a *marketplace.Client.
type Marketplace interface {
	plugins.PluginSourceProvider
	Search(ctx context.Context, query string, page int) (*marketplace.CatalogPage, error)
}

// UnapprovedPermissions are the details of the ERR_PERMISSION_DENIED of SetPluginEnabled.
type UnapprovedPermissions struct {
	Permissions []plugins.PluginPermission `json:"permissions"`
}

func invalid(msg string) error { return &BridgeError{Code: ErrValidationFailed, Message: msg} }

// ListInstalledPlugins returns the installed plugins, sorted by id; none when plugins are not
// available.
func (b *PluginAndWindowBridge) ListInstalledPlugins() ([]plugins.InstalledPluginInfo, error) {
	if b.plugins == nil {
		return []plugins.InstalledPluginInfo{}, nil
	}
	return b.plugins.List(), nil
}

// InstallLocalPlugin installs the package at packagePath, or updates the plugin. A new plugin is
// disabled. The frontend uses InstallLocalPluginInteractive, as it has no paths (I-01).
//
// Errors: a package that is damaged, or not signed by a trusted publisher, is ERR_PLUGIN_SIGNATURE; a
// path that is no .luzplugin file, and a version older than the installed one, are
// ERR_VALIDATION_FAILED.
func (b *PluginAndWindowBridge) InstallLocalPlugin(packagePath string) (*plugins.InstalledPluginInfo, error) {
	return b.install(plugins.NewLocalFSSource(), packagePath)
}

// InstallLocalPluginInteractive shows the file dialog and installs the chosen package, as
// InstallLocalPlugin (D-54). It returns nil, and changes nothing, when the author cancels.
func (b *PluginAndWindowBridge) InstallLocalPluginInteractive() (*plugins.InstalledPluginInfo, error) {
	if b.plugins == nil {
		return nil, invalid(msgNoPlugins)
	}
	if b.pick == nil {
		return nil, MapError(errors.New("bridge: plugin dialog unavailable"))
	}
	path, err := b.pick(installPluginDialogTitle)
	if err != nil || path == "" {
		return nil, MapError(err)
	}
	return b.InstallLocalPlugin(path)
}

// InstallFromMarketplace downloads a version of a plugin and installs it as InstallLocalPlugin does.
// It returns when that is done, which can take minutes. A marketplace that does not answer, or has no
// such version, is ERR_VALIDATION_FAILED.
func (b *PluginAndWindowBridge) InstallFromMarketplace(pluginID, version string) (*plugins.InstalledPluginInfo, error) {
	if b.market == nil {
		return nil, invalid(msgNoMarketplace)
	}
	return b.install(b.market, pluginID+"@"+version)
}

func (b *PluginAndWindowBridge) install(src plugins.PluginSourceProvider, ref string) (*plugins.InstalledPluginInfo, error) {
	if b.plugins == nil {
		return nil, invalid(msgNoPlugins)
	}
	ctx, cancel := context.WithTimeout(b.ctx, maxInstallTime)
	defer cancel()
	info, err := b.plugins.Install(ctx, src, ref)
	if err != nil {
		return nil, mapPluginError(err)
	}
	return &info, nil
}

// SetPluginEnabled enables or disables a plugin. To enable it, approved must have every permission
// that the plugin asks for and that is not approved yet: what the author was shown and agreed to
// (D-54). It is ignored when the plugin is disabled.
//
// Errors: a permission that is not approved is ERR_PERMISSION_DENIED with UnapprovedPermissions as
// details; a paid plugin with no valid license is ERR_LICENSE_REQUIRED; a plugin that is not installed
// is ERR_VALIDATION_FAILED.
func (b *PluginAndWindowBridge) SetPluginEnabled(pluginID string, enabled bool, approved []plugins.PluginPermission) error {
	if b.plugins == nil {
		return invalid(msgNoPlugins)
	}
	if !enabled {
		return mapPluginError(b.plugins.Disable(pluginID))
	}
	return mapPluginError(b.plugins.Enable(pluginID, approved, b.licensed))
}

// UninstallPlugin removes a plugin and its approvals. What it stored in the project stays, and so does
// its license. A plugin that is not installed is ERR_VALIDATION_FAILED.
func (b *PluginAndWindowBridge) UninstallPlugin(pluginID string) error {
	if b.plugins == nil {
		return invalid(msgNoPlugins)
	}
	return mapPluginError(b.plugins.Uninstall(pluginID))
}

// SearchMarketplace returns a page, from 1, of the plugins that match query. Errors as
// InstallFromMarketplace.
func (b *PluginAndWindowBridge) SearchMarketplace(query string, page int) (*marketplace.CatalogPage, error) {
	if b.market == nil {
		return nil, invalid(msgNoMarketplace)
	}
	p, err := b.market.Search(b.ctx, query, page)
	return p, mapPluginError(err)
}

// ActivatePluginLicense checks a license with the license server and stores it. It does not enable the
// plugin. A token that is not a valid license of the plugin is ERR_LICENSE_REQUIRED; a plugin that is
// not installed, and a server that does not answer, are ERR_VALIDATION_FAILED.
func (b *PluginAndWindowBridge) ActivatePluginLicense(pluginID, licenseToken string) (*plugins.EntitlementStatus, error) {
	if b.plugins == nil {
		return nil, invalid(msgNoPlugins)
	}
	installed := false
	for _, p := range b.plugins.List() {
		installed = installed || p.ID == pluginID
	}
	if !installed {
		return nil, mapPluginError(plugins.ErrPluginNotFound)
	}
	if b.licenses == nil {
		return nil, invalid(msgNoLicenses)
	}
	st, err := b.licenses.Activate(b.ctx, pluginID, licenseToken)
	switch {
	case err == nil:
		return &st, nil
	case errors.Is(err, plugins.ErrLicenseRequired) || st.Reason == "":
		return nil, mapPluginError(err)
	}
	slog.Warn("bridge: activate a plugin license", "plugin", pluginID, "error", err) // never has the token
	return nil, invalid(st.Reason)
}

// GetInspectorSchema returns the properties the Inspector edits, in display order: those of Core, and
// then those of the active plugins. It needs no open project.
func (b *PluginAndWindowBridge) GetInspectorSchema() ([]ast.PropertyDescriptor, error) {
	if b.plugins == nil {
		return ast.CoreProperties(), nil
	}
	var active []plugins.PluginManifest
	for _, m := range b.plugins.ActiveManifests() {
		if b.licensed(m) == nil {
			active = append(active, m)
		}
	}
	cs, errs := plugins.CollectContributions(active)
	if len(errs) > 0 {
		slog.Warn("bridge: plugins have contributions that are not used", "count", len(errs), "first", errs[0])
	}
	return plugins.InspectorSchema(ast.CoreProperties(), cs), nil
}

// licensed returns nil when the plugin of m may run: it is free, or has a valid license.
func (b *PluginAndWindowBridge) licensed(m plugins.PluginManifest) error {
	if b.licenses != nil {
		_, err := b.licenses.Check(m.ID, m.Pricing)
		return err
	}
	if m.Pricing.Model == plugins.PricingFree {
		return nil
	}
	return plugins.ErrLicenseRequired
}

// PluginFiles returns the function that finds the files of a plugin that may run, for the pages of
// panels (D-14). It is not a method, so Wails does not bind it.
func PluginFiles(b *PluginAndWindowBridge) func(pluginID string) (fs.FS, bool) {
	return func(pluginID string) (fs.FS, bool) {
		if b.plugins == nil {
			return nil, false
		}
		for _, m := range b.plugins.ActiveManifests() {
			if m.ID == pluginID && b.licensed(m) == nil {
				return b.plugins.Files(pluginID)
			}
		}
		return nil, false
	}
}

// mapPluginError is MapError for the errors of plugins. It has an order of its own: a package with an
// entry outside its folder is a bad package, not a bad path of the project.
func mapPluginError(err error) error {
	var unapproved *plugins.UnapprovedError
	if errors.As(err, &unapproved) {
		return &BridgeError{
			Code: ErrPermissionDenied, Message: "the plugin needs permissions that are not approved",
			Details: UnapprovedPermissions{Permissions: unapproved.Permissions},
		}
	}
	for _, m := range []struct {
		is   error
		code ErrorCode
		msg  string // empty: the text of the error
	}{
		{plugins.ErrPluginSignature, ErrPluginSignature, ""},
		{plugins.ErrLicenseRequired, ErrLicenseRequired, ""},
		{plugins.ErrPluginNotFound, ErrValidationFailed, "the plugin is not installed"},
		{plugins.ErrPluginDowngrade, ErrValidationFailed, "a newer version of the plugin is installed: uninstall it first"},
		{plugins.ErrInvalidSource, ErrValidationFailed, "this is not a plugin package"},
		{marketplace.ErrNotFound, ErrValidationFailed, "the marketplace does not have this plugin or version"},
		{marketplace.ErrUnavailable, ErrValidationFailed, "the marketplace does not answer: check the connection and try again"},
		{marketplace.ErrBadResponse, ErrValidationFailed, "the marketplace sent something unexpected"},
	} {
		if !errors.Is(err, m.is) {
			continue
		}
		if m.msg == "" {
			return &BridgeError{Code: m.code, Message: sanitizeMessage(err.Error())}
		}
		slog.Warn("bridge: plugins", "error", err)
		return &BridgeError{Code: m.code, Message: m.msg}
	}
	return MapError(err)
}
