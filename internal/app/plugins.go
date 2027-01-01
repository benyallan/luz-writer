package app

import (
	"context"
	"crypto/ed25519"
	"log/slog"
	"os"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/plugins"
)

// FileDialogFunc shows a dialog for one file and returns its path, or "" when the author cancels.
type FileDialogFunc func(ctx context.Context, title string) (string, error)

const pluginsLockFile = "plugins.lock"

// openPlugins opens the plugin registry in dataDir. Only one running app may use it, as a registry
// removes what it does not know. Without the registry, which is logged, the app works without plugins:
// a damaged file must not keep the author from the text. unlock is never nil.
func openPlugins(dataDir string, trust plugins.TrustStore) (reg *plugins.Registry, unlock func()) {
	unlock = func() {}
	if dataDir == "" {
		return nil, unlock
	}
	if trust == nil {
		trust = trustNobody{}
	}
	fail := func(err error) (*plugins.Registry, func()) {
		slog.Warn("app: plugins are not available", "error", err)
		return nil, func() {}
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return fail(err)
	}
	release, err := fsutil.TryLock(dataDir, pluginsLockFile)
	if err != nil {
		return fail(err)
	}
	reg, err = plugins.NewRegistry(dataDir, trust)
	if err != nil {
		release()
		return fail(err)
	}
	return reg, release
}

type trustNobody struct{}

func (trustNobody) PublicKey(string) (ed25519.PublicKey, bool) { return nil, false }
