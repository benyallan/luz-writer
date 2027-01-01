package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"sync"

	"github.com/benyallan/luz-writer/internal/bridge"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/workspace/companion"
)

// noOrigin marks a method without a parameter for the window that calls it.
const noOrigin = -1

// companionMethods are the bridge methods a companion window may call. The value is the index of
// the parameter that names the calling window, or noOrigin: it is set to the id the server knows,
// whatever the window sends.
//
// Left out are the methods that open, create or close a project, which belong to the main window
// and its folder dialog, OpenCompanionWindow, and the methods that install, approve or remove plugins. A test fails for a bound method that is neither
// here nor in its list of refused ones.
var companionMethods = map[string]int{
	"ProjectBridge.GetActiveProject":     noOrigin,
	"ProjectBridge.CreateNode":           noOrigin,
	"ProjectBridge.RenameNode":           noOrigin,
	"ProjectBridge.MoveNode":             noOrigin,
	"ProjectBridge.UpdateNodeMetadata":   noOrigin,
	"ProjectBridge.DeleteNode":           noOrigin,
	"ProjectBridge.SaveCompositions":     noOrigin,
	"ProjectBridge.LoadWorkspaceSession": noOrigin,
	"ProjectBridge.SaveWorkspaceSession": noOrigin,

	"DocumentBridge.LoadNodeDocument":          noOrigin,
	"DocumentBridge.SaveNodeDocument":          2,
	"DocumentBridge.ListAllAnchors":            noOrigin,
	"DocumentBridge.ResolveCrossRef":           noOrigin,
	"DocumentBridge.ResolveAnnotationProposal": 3,

	"TypographyBridge.ListEngines":        noOrigin,
	"TypographyBridge.RefreshEngines":     noOrigin,
	"TypographyBridge.GetPreambleCatalog": noOrigin,
	"TypographyBridge.SolvePreamble":      noOrigin,
	"TypographyBridge.SaveEngineConfig":   noOrigin,

	"ExportBridge.SaveExportProfiles":      noOrigin,
	"ExportBridge.RunPreFlight":            noOrigin,
	"ExportBridge.RunPreFlightAllEnabled":  noOrigin,
	"ExportBridge.RunBatchExport":          noOrigin,
	"ExportBridge.CancelActiveBatchExport": noOrigin,
	"ExportBridge.RevealExport":            noOrigin,

	"PluginAndWindowBridge.CloseCompanionWindow": 0, // only itself
	"PluginAndWindowBridge.GetInspectorSchema":   noOrigin,
	"PluginAndWindowBridge.ListInstalledPlugins": noOrigin,
}

// saveSession is the one method that does less for a companion window: see
// Service.SaveCompanionSession.
const saveSession = "ProjectBridge.SaveWorkspaceSession"

// companionCalls returns the handler that runs the calls of companion windows on services, the
// bound bridges. saveOwn saves the session of one window.
func companionCalls(services []any, saveOwn func(windowID, projectID string, st workspace.WorkspaceSessionState) error) companion.CallHandler {
	byName := map[string]reflect.Value{}
	for _, s := range services {
		v := reflect.ValueOf(s)
		byName[v.Type().Elem().Name()] = v
	}
	return func(_ context.Context, method string, args json.RawMessage, windowID string) (any, error) {
		origin, ok := companionMethods[method]
		if !ok {
			return nil, &bridge.BridgeError{Code: bridge.ErrPermissionDenied, Message: "a companion window cannot call this method"}
		}
		service, name, _ := strings.Cut(method, ".")
		fn := byName[service].MethodByName(name)
		in, err := decodeArgs(fn.Type(), args, origin, windowID)
		if err != nil {
			return nil, err
		}
		if method == saveSession {
			return nil, bridge.MapProjectError(saveOwn(windowID, in[0].String(), in[1].Interface().(workspace.WorkspaceSessionState)))
		}
		out := fn.Call(in)
		if err, _ := out[len(out)-1].Interface().(error); err != nil {
			return nil, bridge.MapError(err)
		}
		if len(out) == 1 {
			return nil, nil
		}
		return out[0].Interface(), nil
	}
}

// decodeArgs decodes the JSON array args into the parameters of fn, with windowID as parameter
// origin. Errors do not quote args, which may hold the author's text.
func decodeArgs(fn reflect.Type, args json.RawMessage, origin int, windowID string) ([]reflect.Value, error) {
	invalid := func(format string, a ...any) error {
		return &bridge.BridgeError{Code: bridge.ErrValidationFailed, Message: fmt.Sprintf(format, a...)}
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(args, &raw); err != nil {
		return nil, invalid("the arguments are not a list")
	}
	if len(raw) != fn.NumIn() {
		return nil, invalid("%d arguments, want %d", len(raw), fn.NumIn())
	}
	in := make([]reflect.Value, len(raw))
	for i, r := range raw {
		if i == origin {
			in[i] = reflect.ValueOf(windowID)
			continue
		}
		p := reflect.New(fn.In(i))
		if err := json.Unmarshal(r, p.Interface()); err != nil {
			return nil, invalid("argument %d is not valid", i+1)
		}
		in[i] = p.Elem()
	}
	return in, nil
}

var (
	errNoCompanionAssets = errors.New("app: no frontend for companion windows")
	errShuttingDown      = errors.New("app: shutting down")
)

// companionWindows is the bridge.CompanionWindows of the app. It starts the server with the first
// window.
type companionWindows struct {
	server *companion.Server // nil without a frontend to serve

	mu     sync.Mutex
	closed bool
}

func newCompanionWindows(assets fs.FS, hub *events.Hub, call companion.CallHandler) *companionWindows {
	w := &companionWindows{}
	if assets != nil {
		w.server = companion.NewServer(assets, hub, call)
		w.server.OnClosed(func(windowID string) {
			hub.Publish(events.TopicCompanionClosed, "", bridge.CompanionClosedPayload{WindowID: windowID})
		})
	}
	return w
}

func (w *companionWindows) setPluginFiles(files func(pluginID string) (fs.FS, bool)) {
	if w.server != nil {
		w.server.SetPluginAssets(files)
	}
}

func (w *companionWindows) Open(tab workspace.WorkspaceTab) (windowID, url string, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.server == nil {
		return "", "", errNoCompanionAssets
	}
	if w.closed {
		return "", "", errShuttingDown
	}
	b, err := json.Marshal(tab)
	if err != nil {
		return "", "", err
	}
	if _, err := w.server.Start(); err != nil {
		return "", "", err
	}
	windowID, url = w.server.NewWindow(b)
	return windowID, url, nil
}

func (w *companionWindows) Close(windowID string) error {
	if w.server == nil {
		return nil
	}
	err := w.server.RequestClose(windowID)
	var held *companion.HeldError
	if errors.As(err, &held) {
		return &bridge.CompanionHeldError{Reason: held.Reason}
	}
	return err
}

// shutdown closes every window for good, and waits for their calls in progress until ctx ends.
func (w *companionWindows) shutdown(ctx context.Context) error {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	if w.server == nil {
		return nil
	}
	return w.server.Stop(ctx)
}
