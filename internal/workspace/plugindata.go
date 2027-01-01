package workspace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
)

// The scopes of PluginDataStore.
const (
	ScopeProject    = "project"
	ScopeNode       = "node"
	ScopeAnnotation = "annotation"
)

const (
	// MaxPluginData is the size in bytes of what a plugin may keep at one target, as JSON.
	MaxPluginData = 256 << 10
	// maxPluginDataDepth bounds its levels: the manifest and the node files are indented, so a deep value
	// takes much more space there.
	maxPluginDataDepth = 32
)

// Errors of PluginDataStore. Like ErrNodeNotFound they wrap ast.ErrValidationFailed.
var (
	// ErrInvalidPluginData means that the scope, the target or the payload cannot be.
	ErrInvalidPluginData = fmt.Errorf("workspace: invalid plugin data: %w", ast.ErrValidationFailed)
	// ErrAnnotationNotFound means that no node of the project has the annotation.
	ErrAnnotationNotFound = fmt.Errorf("workspace: annotation not found: %w", ast.ErrValidationFailed)
)

// PluginDataStore reads and writes what a plugin keeps in the open project (specs/05 EP-01): the entry
// of the plugin in the pluginData of the project, of a node of the tree, or of an annotation. The
// entries of other plugins are never returned or changed.
//
// targetID is the id of the project (or empty, for the open one), of the node or of the annotation.
type PluginDataStore struct {
	ws  *Service
	hub *events.Hub
}

// NewPluginDataStore returns a store over the open project of ws. It publishes its changes on hub.
func NewPluginDataStore(ws *Service, hub *events.Hub) *PluginDataStore {
	return &PluginDataStore{ws: ws, hub: hub}
}

// GetPluginData returns the data of the plugin at the target as a JSON object, or nil when it has none.
func (s *PluginDataStore) GetPluginData(ctx context.Context, scope, targetID, pluginID string) (json.RawMessage, error) {
	m, err := s.ws.Active()
	if err != nil {
		return nil, err
	}
	var all workspace.PluginDataMap
	if scope == ScopeAnnotation {
		_, a, err := findAnnotation(ctx, s.ws.Docs(), m.Tree, targetID)
		if err != nil {
			return nil, err
		}
		all = a.PluginData
	} else {
		at, err := manifestPluginData(m, scope, targetID)
		if err != nil {
			return nil, err
		}
		all = *at
	}
	data := all.Namespace(pluginID)
	if data == nil {
		return nil, nil
	}
	b, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("workspace: encode plugin data: %w", err)
	}
	return b, nil
}

// SetPluginData replaces the data of the plugin at the target with payload, a JSON object. It publishes
// project:manifest-updated, or document:updated for an annotation, with origin "".
func (s *PluginDataStore) SetPluginData(ctx context.Context, scope, targetID, pluginID string, payload json.RawMessage) error {
	data, err := decodePluginData(payload)
	if err != nil {
		return err
	}
	if scope != ScopeAnnotation {
		m, err := s.ws.setPluginData(scope, targetID, pluginID, data)
		if err != nil {
			return err
		}
		s.hub.Publish(events.TopicProjectManifestUpdated, "", m)
		return nil
	}

	m, err := s.ws.Active()
	if err != nil {
		return err
	}
	docs := s.ws.Docs()
	nodeID, _, err := findAnnotation(ctx, docs, m.Tree, targetID)
	if err != nil {
		return err
	}
	_, rev, err := docs.UpdateWithRevision(nodeID, func(doc *ast.NodeDocument) error {
		a := annotationOf(doc, targetID)
		if a == nil { // removed since it was found
			return ErrAnnotationNotFound
		}
		setNamespace(&a.PluginData, pluginID, data)
		return nil
	})
	if err != nil {
		return err
	}
	s.hub.Publish(events.TopicDocumentUpdated, "", DocumentUpdatedPayload{NodeID: nodeID, Revision: rev})
	return nil
}

// setPluginData is SetPluginData for what the manifest holds. It returns a copy of the saved manifest.
func (s *Service) setPluginData(scope, targetID, pluginID string, data map[string]any) (*workspace.ProjectManifest, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.manifest == nil {
		return nil, ErrProjectNotOpen
	}
	m := cloneManifest(s.manifest)
	all, err := manifestPluginData(m, scope, targetID)
	if err != nil {
		return nil, err
	}
	setNamespace(all, pluginID, data)
	if err := s.writeManifestLocked(*m); err != nil {
		return nil, err
	}
	s.manifest = m
	return cloneManifest(m), nil
}

func setNamespace(all *workspace.PluginDataMap, pluginID string, data map[string]any) {
	if *all == nil {
		*all = workspace.PluginDataMap{}
	}
	(*all)[pluginID] = data
}

// manifestPluginData returns the pluginData of the project or of a node in m.
func manifestPluginData(m *workspace.ProjectManifest, scope, targetID string) (*workspace.PluginDataMap, error) {
	switch scope {
	case ScopeProject:
		if targetID != "" && targetID != m.ProjectID {
			return nil, fmt.Errorf("%w: the open project has another id", ErrInvalidPluginData)
		}
		return &m.PluginData, nil
	case ScopeNode:
		path, ok := findNode(m.Tree, targetID)
		if !ok {
			return nil, ErrNodeNotFound
		}
		return &nodeAt(m.Tree, path).PluginData, nil
	}
	return nil, fmt.Errorf("%w: the scope must be %s, %s or %s", ErrInvalidPluginData, ScopeProject, ScopeNode, ScopeAnnotation)
}

func decodePluginData(payload json.RawMessage) (map[string]any, error) {
	if len(payload) > MaxPluginData {
		return nil, fmt.Errorf("%w: the payload has more than %d KiB", ErrInvalidPluginData, MaxPluginData>>10)
	}
	if !json.Valid(payload) {
		return nil, fmt.Errorf("%w: the payload is not JSON", ErrInvalidPluginData)
	}
	dec := json.NewDecoder(bytes.NewReader(payload))
	dec.UseNumber()
	var data map[string]any
	if err := dec.Decode(&data); err != nil || data == nil {
		return nil, fmt.Errorf("%w: the payload must be an object", ErrInvalidPluginData)
	}
	if deeperThan(data, maxPluginDataDepth) {
		return nil, fmt.Errorf("%w: the payload has more than %d levels", ErrInvalidPluginData, maxPluginDataDepth)
	}
	if at, n, found := workspace.FindUnsafeNumber(data); found {
		return nil, fmt.Errorf("%w: %s: integers outside ±(2^53-1) must be strings, got %s", ErrInvalidPluginData, at, n)
	}
	return data, nil
}

// deeperThan tells whether v has more than max levels of objects and arrays.
func deeperThan(v any, max int) bool {
	var values []any
	switch v := v.(type) {
	case map[string]any:
		values = slices.Collect(maps.Values(v))
	case []any:
		values = v
	default:
		return false
	}
	return max == 0 || slices.ContainsFunc(values, func(x any) bool { return deeperThan(x, max-1) })
}

// findAnnotation looks for the annotation in the nodes of tree, in their order. A node that cannot be
// read is an error only when no other has the annotation.
func findAnnotation(ctx context.Context, docs *DocStore, tree []workspace.NodeItem, id string) (nodeID string, _ *ast.Annotation, err error) {
	if docs == nil {
		return "", nil, ErrProjectNotOpen
	}
	var quoted bytes.Buffer // as in the file, so most nodes need no decoding
	enc := json.NewEncoder(&quoted)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(id); err != nil {
		return "", nil, fmt.Errorf("workspace: encode annotation id: %w", err)
	}
	text := bytes.TrimSpace(quoted.Bytes())

	var failed error
	for _, n := range contentNodes(tree) {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		doc, err := docs.loadContaining(n.ID, text)
		if err != nil {
			failed = errors.Join(failed, err)
		} else if doc != nil {
			if a := annotationOf(doc, id); a != nil {
				return n.ID, a, nil
			}
		}
	}
	if failed != nil {
		return "", nil, failed
	}
	return "", nil, ErrAnnotationNotFound
}

func annotationOf(doc *ast.NodeDocument, id string) *ast.Annotation {
	for i := range doc.Annotations {
		if doc.Annotations[i].ID == id {
			return &doc.Annotations[i]
		}
	}
	return nil
}

// loadContaining is Load, except that it returns nil for a node whose file does not have text.
func (s *DocStore) loadContaining(nodeID string, text []byte) (*ast.NodeDocument, error) {
	if err := checkNodeID(nodeID); err != nil {
		return nil, err
	}
	unlock := s.locks.RLock(nodeID)
	data, err := s.readNode(nodeID)
	unlock()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.locks.Forget(nodeID)
		}
		return nil, missingOr(nodeID, "read", err)
	}
	if !bytes.Contains(data, text) {
		return nil, nil
	}
	doc, err := decodeNode(nodeID, data)
	if err != nil {
		return nil, err
	}
	return &doc, nil
}
