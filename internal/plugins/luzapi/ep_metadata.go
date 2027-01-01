package luzapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/benyallan/luz-writer/internal/plugins"
	"github.com/benyallan/luz-writer/internal/plugins/sandbox"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// MetadataStore keeps the data of plugins in the open project. workspace.PluginDataStore is one.
type MetadataStore interface {
	// GetPluginData returns nil when the plugin has no data at the target.
	GetPluginData(ctx context.Context, scope, targetID, pluginID string) (json.RawMessage, error)
	SetPluginData(ctx context.Context, scope, targetID, pluginID string, payload json.RawMessage) error
}

var (
	errArguments = errors.New("scope and targetId must be strings")
	// errStorage hides the cause from the script: it may name folders of the user.
	errStorage = errors.New("the data could not be read or saved")
)

// MetadataNamespace is luz.metadata (EP-01), for plugins with workspace:metadata:
//
//	luz.metadata.get(scope, targetId)           // the object that was set, or undefined
//	luz.metadata.set(scope, targetId, payload)  // replaces it
//
// scope is "project", "node" or "annotation". targetId is the id of it; for the project it may be
// left out (undefined, null or ""). The plugin only ever gets its own data.
func MetadataNamespace(store MetadataStore) sandbox.Namespace {
	return sandbox.Namespace{
		Name:       "metadata",
		Permission: plugins.PermWorkspaceMetadata,
		Methods: map[string]sandbox.Method{
			"get": func(ctx context.Context, pluginID string, args []json.RawMessage) (any, error) {
				scope, target, err := metadataTarget(args)
				if err != nil {
					return nil, err
				}
				data, err := store.GetPluginData(ctx, scope, target, pluginID)
				if err != nil {
					return nil, metadataError(ctx, pluginID, err)
				}
				if data == nil { // not a RawMessage in an interface, which would be null
					return nil, nil
				}
				return data, nil
			},
			"set": func(ctx context.Context, pluginID string, args []json.RawMessage) (any, error) {
				scope, target, err := metadataTarget(args)
				if err != nil {
					return nil, err
				}
				if err := ctx.Err(); err != nil { // the script was given up: it must not write any more
					return nil, err
				}
				return nil, metadataError(ctx, pluginID, store.SetPluginData(ctx, scope, target, pluginID, argument(args, 2)))
			},
		},
	}
}

// argument returns args[i], or null, which is also what the sandbox makes of undefined.
func argument(args []json.RawMessage, i int) json.RawMessage {
	if i >= len(args) {
		return json.RawMessage("null")
	}
	return args[i]
}

func metadataTarget(args []json.RawMessage) (scope, target string, err error) {
	// null leaves a string empty.
	if json.Unmarshal(argument(args, 0), &scope) != nil || json.Unmarshal(argument(args, 1), &target) != nil {
		return "", "", errArguments
	}
	return scope, target, nil
}

// metadataError returns the errors that are for the script, and logs the others.
func metadataError(ctx context.Context, pluginID string, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, own := range []error{workspace.ErrInvalidPluginData, workspace.ErrNodeNotFound, workspace.ErrAnnotationNotFound, workspace.ErrProjectNotOpen} {
		if errors.Is(err, own) {
			return err
		}
	}
	slog.Error("plugins: metadata", "plugin", pluginID, "err", err)
	return errStorage
}
