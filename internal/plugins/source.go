package plugins

import "context"

// PluginSourceProvider fetches a plugin package for Registry.Install
// (references/05 §SOURCES). ID names the source ("local-fs",
// "cloud-marketplace") and is recorded as InstalledPluginInfo.Source. Fetch
// resolves ref to the path of a .luzplugin file on local disk; the registry
// reads and verifies it with ReadPackage and never trusts the source.
type PluginSourceProvider interface {
	ID() string
	Fetch(ctx context.Context, ref string) (path string, err error)
}
