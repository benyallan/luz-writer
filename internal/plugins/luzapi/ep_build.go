package luzapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"sync"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/exporter"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/plugins"
	"github.com/benyallan/luz-writer/internal/plugins/sandbox"
)

const (
	buildNamespace   = "build"
	onCompletedEvent = "onCompleted"
	exportsDir       = "exports"
	// maxWaitingBuilds bounds the events that wait for a plugin. An export of more files at once than that,
	// with a slow plugin, loses the last ones for that plugin.
	maxWaitingBuilds = 1024
)

// BuildNamespace is luz.build (EP-04), for plugins with build:postprocess:
//
//	luz.build.onCompleted(event => { … })  // event is an exporter.BuildCompletedEvent
//
// BuildEvents calls the callbacks.
func BuildNamespace() sandbox.Namespace {
	return sandbox.Namespace{Name: buildNamespace, Permission: plugins.PermBuildPostprocess, Events: []string{onCompletedEvent}}
}

// Emitter is the part of a sandbox.Runtime that BuildEvents needs.
type Emitter interface {
	Emit(ctx context.Context, namespace, event string, args ...any) error
}

// BuildEvents passes the completed exports on to the running plugins. The export never waits for a
// plugin: each one has a queue and a goroutine of its own.
type BuildEvents struct {
	project func() (id, root string, err error)

	mu     sync.Mutex
	queues map[*buildQueue]struct{}
}

type buildQueue struct {
	pluginID string
	events   chan completedBuild
}

type completedBuild struct {
	event exporter.BuildCompletedEvent
	root  string // of the project that was exported
}

// NewBuildEvents returns a BuildEvents. Its Completed is for BatchExporter.OnBuildCompleted. project is the
// id and the directory of the open project.
func NewBuildEvents(project func() (id, root string, err error)) *BuildEvents {
	return &BuildEvents{project: project, queues: map[*buildQueue]struct{}{}}
}

// Completed gives ev to every attached plugin. It drops an export that ends after its project was closed, as
// a cancelled one that is slow to stop may: the directory would be that of another project.
func (b *BuildEvents) Completed(ev exporter.BuildCompletedEvent) {
	id, root, err := b.project()
	if err != nil || id != ev.ProjectID {
		slog.Warn("plugins: a build ended after its project was closed", "output", ev.OutputPath, "err", err)
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for q := range b.queues {
		own := ev
		own.PluginData = nil
		if data := ev.PluginData.Namespace(q.pluginID); data != nil {
			own.PluginData = workspace.PluginDataMap{q.pluginID: data}
		}
		select {
		case q.events <- completedBuild{own, root}:
		default:
			slog.Warn("plugins: a plugin is too slow, and misses a build", "plugin", q.pluginID, "output", ev.OutputPath)
		}
	}
}

// Attach calls the luz.build.onCompleted callbacks of r, the runtime of pluginID, for every export from
// now on, until detach or until r is closed. detach ends a running callback, and does not wait for it.
func (b *BuildEvents) Attach(pluginID string, r Emitter) (detach func()) {
	q := &buildQueue{pluginID: pluginID, events: make(chan completedBuild, maxWaitingBuilds)}
	ctx, cancel := context.WithCancel(context.Background())
	stop := func() {
		cancel()
		b.mu.Lock()
		delete(b.queues, q)
		b.mu.Unlock()
	}
	b.mu.Lock()
	b.queues[q] = struct{}{}
	b.mu.Unlock()
	go func() {
		defer stop()
		for {
			select {
			case <-ctx.Done():
				return
			case c := <-q.events:
				err := r.Emit(context.WithValue(ctx, rootKey{}, c.root), buildNamespace, onCompletedEvent, c.event)
				if errors.Is(err, sandbox.ErrClosed) || ctx.Err() != nil {
					return
				}
				if err != nil {
					slog.Warn("plugins: onCompleted failed", "plugin", pluginID, "output", c.event.OutputPath, "err", err)
				}
			}
		}
	}()
	return stop
}

// rootKey is the context key of the directory of the project that a callback is about.
type rootKey struct{}

var errWriteArguments = errors.New("writeFile needs a path, and a string, an ArrayBuffer or a Uint8Array")

// ExportWriterNamespace is luz.exports (EP-04), for plugins with fs:export-write:
//
//	luz.exports.writeFile(path, data)
//
// path is relative to the exports directory of the project, with "/", and folders in it are made. data is an
// ArrayBuffer, a Uint8Array, or a string, which is written as UTF-8. A file that is there is replaced. A
// path that leads out of the directory is plugins.ErrPermissionDenied. One message of the sandbox bounds
// the size: somewhat less than 12 MiB for bytes, and than 16 MiB for a string.
//
// In a callback of luz.build.onCompleted the project is the one that was exported, also when the author has opened another one
// since. Otherwise it is the open one, whose directory is projectRoot.
func ExportWriterNamespace(projectRoot func() (string, error)) sandbox.Namespace {
	return sandbox.Namespace{
		Name:       exportsDir,
		Permission: plugins.PermFSExportWrite,
		Methods: map[string]sandbox.Method{
			"writeFile": func(ctx context.Context, pluginID string, args []json.RawMessage) (any, error) {
				var rel, text string
				data, isBytes := sandbox.DecodeBytes(argument(args, 1))
				if json.Unmarshal(argument(args, 0), &rel) != nil || rel == "" {
					return nil, errWriteArguments
				}
				if !isBytes {
					if string(argument(args, 1)) == "null" || json.Unmarshal(args[1], &text) != nil {
						return nil, errWriteArguments
					}
					data = []byte(text)
				}
				root, _ := ctx.Value(rootKey{}).(string)
				if root == "" {
					var err error
					if root, err = projectRoot(); err != nil {
						return nil, err
					}
				}
				if err := ctx.Err(); err != nil { // the script was given up: it must not write any more
					return nil, err
				}
				err := writeExport(root, rel, data)
				if errors.Is(err, fsutil.ErrPathTraversal) {
					return nil, fmt.Errorf("%w: %q does not lead to a place inside the exports folder", plugins.ErrPermissionDenied, rel)
				}
				if err != nil { // the script does not learn where the project is
					slog.Error("plugins: write an export", "plugin", pluginID, "err", err)
					return nil, fmt.Errorf("%q could not be written", rel)
				}
				return nil, nil
			},
		},
	}
}

// writeExport writes data to rel in the exports directory of the project at root. Every step goes through an
// os.Root, so a symlink cannot lead it elsewhere. The exports directory itself must not be one either: it
// could lead to the files of the project.
func writeExport(root, rel string, data []byte) error {
	if err := fsutil.CheckRelPath(rel); err != nil {
		return err
	}
	project, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer project.Close()
	if err := project.Mkdir(exportsDir, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	exports, err := project.OpenRoot(exportsDir)
	if err != nil {
		return fsutil.AsTraversal(err, exportsDir)
	}
	defer exports.Close()
	opened, err := exports.Stat(".")
	if err != nil {
		return err
	}
	if entry, err := project.Lstat(exportsDir); err != nil {
		return err
	} else if !entry.IsDir() || !os.SameFile(entry, opened) {
		return fmt.Errorf("%s is not a directory of its own: %w", exportsDir, fsutil.ErrPathTraversal)
	}
	if dir := path.Dir(path.Clean(rel)); dir != "." {
		if err := exports.MkdirAll(dir, 0o755); err != nil {
			return fsutil.AsTraversal(err, rel)
		}
	}
	return fsutil.AtomicWriteFileInRoot(exports, rel, data, 0o644)
}
