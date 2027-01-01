package plugins

// Replace is replace, for the tests.
func (g *PermissionGate) Replace(m PluginManifest, perms []PluginPermission) (undo func() error, err error) {
	return g.replace(m, perms)
}
