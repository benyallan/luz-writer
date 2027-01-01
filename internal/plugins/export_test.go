package plugins

// Replace is replace, for the tests.
func (g *PermissionGate) Replace(m PluginManifest, perms []PluginPermission) (undo func() error, err error) {
	return g.replace(m, perms)
}

// SetEnabled enables a plugin with everything it asks for, or disables it.
func (r *Registry) SetEnabled(id string, on bool) error {
	if on {
		return r.Enable(id, KnownPermissions(), nil)
	}
	return r.Disable(id)
}
