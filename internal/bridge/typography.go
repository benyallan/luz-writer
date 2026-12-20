package bridge

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"syscall"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/compiler/solver"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// CatalogProvider returns the preamble options of the effective catalog: the Core options plus
// those contributed by the active plugins. It is called on every TypographyBridge request, so a
// plugin enabled or disabled at runtime shows up at once. Each call must return fresh values
// that the bridge may keep, with unique valid IDs.
type CatalogProvider func() []solver.PreambleOption

// CoreCatalog is the default CatalogProvider: the Core options only (solver.CoreOptionsA and
// solver.CoreOptionsB). Plugin options (LW-070) are added by a provider that appends theirs to
// this one.
func CoreCatalog() []solver.PreambleOption {
	return append(solver.CoreOptionsA(), solver.CoreOptionsB()...)
}

// EngineProber reports the status of the registered TeX engines. *engines.EngineProbe
// implements it.
type EngineProber interface {
	// ProbeAll returns the cached result, probing only the first time.
	ProbeAll(ctx context.Context) []engines.EngineStatus
	// Refresh probes again and replaces the cached result.
	Refresh(ctx context.Context) []engines.EngineStatus
}

// EngineConfigStore is the part of the workspace service TypographyBridge uses.
// *workspace.Service implements it.
type EngineConfigStore interface {
	Root() (string, error)
	// Active returns a copy of the open project's manifest.
	Active() (*workspace.ProjectManifest, error)
	SaveEngineConfig(cfg workspace.EngineConfiguration) (*workspace.ProjectManifest, error)
}

// EventPublisher publishes an event to the frontend windows. *events.Hub implements it.
type EventPublisher interface {
	Publish(topic string, origin string, payload any)
}

// TypographyDeps are the collaborators of a TypographyBridge.
type TypographyDeps struct {
	// Workspace persists the engine configuration of the open project. Required.
	Workspace EngineConfigStore
	// Events receives project:manifest-updated after a save. Required.
	Events EventPublisher
	// Probe reports the installed engines. Required.
	Probe EngineProber
	// Registry is the engine registry; nil means engines.DefaultRegistry().
	Registry *engines.Registry
	// Catalog is the effective catalog; nil means CoreCatalog.
	Catalog CatalogProvider
	// Context is the application context: engine detection stops when it is cancelled (app
	// shutdown). Nil means context.Background(). It is a dependency rather than a Startup
	// method so that Wails does not bind it as a frontend call.
	Context context.Context
}

// TypographyBridge is the Wails service for engine detection, the preamble catalog and the
// preamble solver (specs/06 §3, references/06-ipc.min.md §TypographyBridge, D-39). Every
// exported method is bound to the frontend; all errors it returns are *BridgeError.
type TypographyBridge struct {
	ctx     context.Context
	ws      EngineConfigStore
	events  EventPublisher
	probe   EngineProber
	reg     *engines.Registry
	catalog CatalogProvider
}

// customPreambleExt is the extension a project custom preamble file must have (D-39).
const customPreambleExt = ".tex"

// errMissingTypographyDeps is returned by NewTypographyBridge when a required dependency is nil.
var errMissingTypographyDeps = errors.New("bridge: NewTypographyBridge: Workspace, Events and Probe are required")

// NewTypographyBridge returns a TypographyBridge over deps and registers the domain errors its
// methods can return with the bridge error mapping. It returns an error when Workspace, Events
// or Probe is nil (a wiring bug, found at startup).
func NewTypographyBridge(deps TypographyDeps) (*TypographyBridge, error) {
	if deps.Workspace == nil || deps.Events == nil || deps.Probe == nil {
		return nil, errMissingTypographyDeps
	}
	if deps.Registry == nil {
		deps.Registry = engines.DefaultRegistry()
	}
	if deps.Catalog == nil {
		deps.Catalog = CoreCatalog
	}
	if deps.Context == nil {
		deps.Context = context.Background()
	}
	registerSharedErrors()
	Register(engines.ErrEngineNotFound, ErrEngineNotFound)
	return &TypographyBridge{
		ctx:     deps.Context,
		ws:      deps.Workspace,
		events:  deps.Events,
		probe:   deps.Probe,
		reg:     deps.Registry,
		catalog: deps.Catalog,
	}, nil
}

// ListEngines returns the status of every registered engine, in registry order. The first call
// probes the engine binaries; later calls return the cached result.
func (b *TypographyBridge) ListEngines() ([]engines.EngineStatus, error) {
	return nonNilStatuses(b.probe.ProbeAll(b.ctx)), nil
}

// RefreshEngines probes the engine binaries again, ignoring the cached result, and returns the
// new status of every registered engine, in registry order (D-46). ListEngines and the exports
// use the new result from then on, so TeX installed while the app runs is found without a
// restart, as long as it is in a directory the app already searches: the PATH of a running
// process does not change.
func (b *TypographyBridge) RefreshEngines() ([]engines.EngineStatus, error) {
	return nonNilStatuses(b.probe.Refresh(b.ctx)), nil
}

// nonNilStatuses returns st, or an empty slice for nil, so the JSON is always an array.
func nonNilStatuses(st []engines.EngineStatus) []engines.EngineStatus {
	if st == nil {
		return []engines.EngineStatus{}
	}
	return st
}

// GetPreambleCatalog returns the effective catalog (Core plus active plugin options), sorted by
// Weight then ID. Hidden options are included: the UI hides them by their hidden flag.
func (b *TypographyBridge) GetPreambleCatalog() ([]solver.PreambleOption, error) {
	cat, err := b.buildCatalog()
	if err != nil {
		return nil, MapError(err)
	}
	return cat.All(), nil
}

// SolvePreamble runs the solver in interactive mode over the effective catalog for engineID
// ("" selects the default engine) and userValues. The open project's defaultLanguage sets the
// default of core.babel (D-43); with no project open the catalog default is used. Conflicts and
// invalid values come back as result issues, not errors.
//
// Errors: an unknown engineID is ERR_ENGINE_NOT_FOUND; a dependency cycle is
// ERR_CYCLIC_DEPENDENCY with Details {"nodes": [...]} listing the option IDs on the cycle,
// sorted; anything else is ERR_INTERNAL.
func (b *TypographyBridge) SolvePreamble(engineID string, userValues map[string]any) (*solver.SolveResult, error) {
	res, err := b.solve(engineID, userValues)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// SaveEngineConfig validates cfg and saves it as the engineConfig of the open project (D-39).
//
// Validation, before anything is written:
//   - defaultEngine must be an engine of the registry;
//   - every preambleOptions value of a catalog option must be valid for its control
//     (solver.NormalizeValue); null is accepted and switches the option off. Values for hidden
//     options and unknown "core.*" IDs are rejected. IDs of other namespaces that are not in
//     the catalog (a disabled or uninstalled plugin) are kept as they are, like pluginData;
//   - the values must solve for defaultEngine without a solver error (a dependency cycle or a
//     template failure). Conflicts are allowed: the editor shows them as issues and batch
//     export refuses them;
//   - customPreambleFile, when set, must be a project-relative path that stays inside the
//     project (fsutil.SafeJoin) and ends in ".tex". The file does not need to exist yet.
//
// A validation failure is ERR_VALIDATION_FAILED with Details listing one {field, message} per
// problem. With no project open it is ERR_PROJECT_NOT_OPEN. On success project.luz.json is
// written atomically and project:manifest-updated is published with the saved manifest.
func (b *TypographyBridge) SaveEngineConfig(cfg workspace.EngineConfiguration) error {
	root, err := b.ws.Root()
	if err != nil {
		return MapError(err)
	}
	problems, err := b.validateEngineConfig(root, cfg)
	if err != nil {
		return MapError(err)
	}
	if len(problems) > 0 {
		return validationError(problems)
	}
	m, err := b.ws.SaveEngineConfig(cfg)
	if err != nil {
		var ves workspace.ValidationErrors
		if errors.As(err, &ves) {
			return validationError(fromValidationErrors(ves))
		}
		return MapError(err)
	}
	b.events.Publish(events.TopicProjectManifestUpdated, "", m)
	return nil
}

// FieldProblem is one item of the Details of an ERR_VALIDATION_FAILED from SaveEngineConfig.
// Field is a JSON path into the EngineConfiguration, such as "preambleOptions.core.babel".
type FieldProblem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// validateEngineConfig returns the D-39 problems of cfg, sorted by field, or an error when the
// check itself could not run (an invalid catalog, an I/O error resolving the custom file).
func (b *TypographyBridge) validateEngineConfig(root string, cfg workspace.EngineConfiguration) ([]FieldProblem, error) {
	var problems []FieldProblem
	add := func(field, format string, args ...any) {
		problems = append(problems, FieldProblem{Field: field, Message: fmt.Sprintf(format, args...)})
	}

	engineKnown := false
	if cfg.DefaultEngine == "" {
		add("defaultEngine", "must name a TeX engine")
	} else if _, err := b.reg.Get(cfg.DefaultEngine); err != nil {
		add("defaultEngine", "unknown engine %q", cfg.DefaultEngine)
	} else {
		engineKnown = true
	}

	cat, err := b.buildCatalog()
	if err != nil {
		return nil, err
	}
	valuesOK := true
	for _, id := range sortedKeys(cfg.PreambleOptions) {
		field := "preambleOptions." + id
		o, ok := cat.Get(id)
		switch {
		case !ok && strings.HasPrefix(id, "core."):
			add(field, "unknown core preamble option")
			valuesOK = false
		case !ok:
			// An option of a plugin that is not active: kept untouched.
		case o.Hidden:
			add(field, "option is not user-editable")
			valuesOK = false
		case cfg.PreambleOptions[id] == nil:
			// null switches the option off.
		default:
			if _, err := solver.NormalizeValue(o, cfg.PreambleOptions[id]); err != nil {
				add(field, "invalid value for a %s option", o.Control)
				valuesOK = false
			}
		}
	}

	if engineKnown && valuesOK {
		if _, err := b.solve(cfg.DefaultEngine, cfg.PreambleOptions); err != nil {
			var be *BridgeError
			if errors.As(err, &be) && be.Code != ErrInternal {
				add("preambleOptions", "%s", be.Message)
			} else {
				return nil, err
			}
		}
	}

	if cfg.CustomPreambleFile != nil {
		p, err := b.checkCustomPreamble(root, *cfg.CustomPreambleFile)
		if err != nil {
			return nil, err
		}
		if p != "" {
			add("customPreambleFile", "%s", p)
		}
	}

	slices.SortStableFunc(problems, func(a, b FieldProblem) int { return strings.Compare(a.Field, b.Field) })
	return problems, nil
}

// checkCustomPreamble returns a problem message for rel, "" when it is valid, or an error when
// it could not be checked.
func (b *TypographyBridge) checkCustomPreamble(root, rel string) (string, error) {
	if strings.TrimSpace(rel) == "" {
		return "must be a project-relative path or null", nil
	}
	if _, err := fsutil.SafeJoin(root, rel); err != nil {
		if errors.Is(err, fsutil.ErrPathTraversal) {
			return "must be a project-relative path inside the project", nil
		}
		// A part of the path that is a file, not a folder, or a symlink loop: the user can fix
		// the path, so it is a field problem (LW-189). The underlying error holds the absolute
		// path: it is not shown. Any other failure (permission, I/O, the project root itself)
		// is not the field's fault and stays an internal error (LW-229).
		if errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) || errors.Is(err, fsutil.ErrTooManySymlinks) {
			return "cannot be resolved inside the project: a part of the path is a file, not a folder, or a link that cannot be followed", nil
		}
		return "", err
	}
	base := rel[strings.LastIndexAny(rel, `/\`)+1:]
	// The extension check is case-sensitive on purpose (LW-189): D-39 says "ending in .tex",
	// so "preamble.TEX" is refused with this message and the user renames it.
	if !strings.HasSuffix(base, customPreambleExt) || base == customPreambleExt {
		return "must name a " + customPreambleExt + " file", nil
	}
	return "", nil
}

// solve runs the solver in interactive mode over the effective catalog. Errors are already
// mapped: ERR_ENGINE_NOT_FOUND, ERR_CYCLIC_DEPENDENCY (Details {"nodes"}) or ERR_INTERNAL.
func (b *TypographyBridge) solve(engineID string, userValues map[string]any) (solver.SolveResult, error) {
	cat, err := b.buildCatalog()
	if err != nil {
		return solver.SolveResult{}, MapError(err)
	}
	language := ""
	if m, err := b.ws.Active(); err == nil && m != nil {
		language = m.DefaultLanguage
	}
	res, err := solver.NewSolver(cat, b.reg).Solve(solver.SolveInput{
		EngineID:   engineID,
		UserValues: userValues,
		Mode:       solver.Interactive,
		Language:   language,
	})
	if err != nil {
		var cyc *solver.ErrCyclicPreambleDependency
		if errors.As(err, &cyc) {
			return solver.SolveResult{}, &BridgeError{
				Code:    ErrCyclicDependency,
				Message: "the preamble options form a dependency cycle: " + strings.Join(cyc.Nodes, ", "),
				Details: map[string][]string{"nodes": slices.Clone(cyc.Nodes)},
			}
		}
		return solver.SolveResult{}, MapError(err)
	}
	return res, nil
}

// buildCatalog registers the provider's options in a new catalog. A provider that returns an
// invalid or duplicate option is a programming error, reported as ERR_INTERNAL.
func (b *TypographyBridge) buildCatalog() (*solver.Catalog, error) {
	cat := solver.NewCatalog()
	if err := cat.Register(b.catalog()...); err != nil {
		return nil, fmt.Errorf("bridge: preamble catalog: %w", err)
	}
	return cat, nil
}

func validationError(problems []FieldProblem) *BridgeError {
	msgs := make([]string, len(problems))
	for i, p := range problems {
		msgs[i] = p.Field + ": " + p.Message
	}
	return &BridgeError{
		Code:    ErrValidationFailed,
		Message: sanitizeMessage("invalid engine configuration: " + strings.Join(msgs, "; ")),
		Details: problems,
	}
}

func fromValidationErrors(ves workspace.ValidationErrors) []FieldProblem {
	out := make([]FieldProblem, len(ves))
	for i, e := range ves {
		out[i] = FieldProblem{Field: e.Path, Message: e.Message}
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
