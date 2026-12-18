package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	domain "github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/events"
	"github.com/benyallan/luz-writer/internal/workspace"
)

// DocumentWorkspace is the part of the open project the DocumentBridge reads and writes.
// *workspace.Service satisfies it.
type DocumentWorkspace interface {
	// Active returns a copy of the open project's manifest, or workspace.ErrProjectNotOpen.
	Active() (*domain.ProjectManifest, error)
	// Docs returns the DocStore of the open project, or nil when no project is open.
	Docs() *workspace.DocStore
}

// DocumentDeps are the collaborators of a DocumentBridge.
type DocumentDeps struct {
	// Workspace is the open project. Required.
	Workspace DocumentWorkspace
	// Hub receives document:updated after every save and proposal resolution. Required: the
	// ProposalService (EP-06) publishes on it directly.
	Hub *events.Hub
}

// DocumentBridge is the Wails service for node documents (specs/06 §3, references/06-ipc.min.md
// §DocumentBridge): load and save the AST of a content node, list and resolve cross-reference
// anchors, and resolve EP-06 annotation proposals. Every exported method is bound to the
// frontend; all errors it returns are *BridgeError.
//
// SearchWorkspace is not implemented yet: it needs the EP-05 workspace index and is added by
// LW-073 (no stub, so the Wails bindings only list working methods).
type DocumentBridge struct {
	ws  DocumentWorkspace
	hub *events.Hub

	// writes counts the node writes in progress (SaveNodeDocument, ResolveAnnotationProposal),
	// so shutdown can wait for them before closing the project (WaitForDocumentWrites, LW-212).
	writesMu sync.Mutex
	writes   int
	idle     chan struct{} // closed when writes drops back to 0
	// closing is set when shutdown starts waiting (WaitForDocumentWrites): from then on new
	// writes are refused, so none can start after the wait reported "idle" (LW-214).
	closing bool
}

// errAppClosing refuses a node write that arrives once shutdown has started.
var errAppClosing = &BridgeError{Code: ErrProjectNotOpen, Message: "the app is closing; the change was not saved"}

// beginWrite records a node write in progress; the returned function ends it. Once shutdown
// has started it records nothing and returns errAppClosing.
func (b *DocumentBridge) beginWrite() (func(), error) {
	b.writesMu.Lock()
	if b.closing {
		b.writesMu.Unlock()
		return nil, errAppClosing
	}
	if b.writes == 0 {
		b.idle = make(chan struct{})
	}
	b.writes++
	b.writesMu.Unlock()
	return func() {
		b.writesMu.Lock()
		b.writes--
		if b.writes == 0 {
			close(b.idle)
		}
		b.writesMu.Unlock()
	}, nil
}

// WaitForDocumentWrites waits until no node write of b is in progress, at most timeout. It
// reports whether every write finished. Called at shutdown before the project is closed
// (LW-212), so a save that reached Go just before the app quits is not cut off. From the call
// on, b refuses new writes with ERR_PROJECT_NOT_OPEN ("the app is closing"), so no write can
// start between the wait and the close (LW-214). It is a function, not a method, so Wails does
// not bind it for the frontend (06-ipc §DocumentBridge).
func WaitForDocumentWrites(b *DocumentBridge, timeout time.Duration) bool {
	b.writesMu.Lock()
	b.closing = true
	if b.writes == 0 {
		b.writesMu.Unlock()
		return true
	}
	idle := b.idle
	b.writesMu.Unlock()
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-idle:
		return true
	case <-t.C:
		return false
	}
}

// errMissingDocumentDeps is returned by NewDocumentBridge when a required dependency is nil.
var errMissingDocumentDeps = errors.New("bridge: NewDocumentBridge: Workspace and Hub are required")

var registerDocumentErrorsOnce sync.Once

// registerDocumentErrors maps the sentinel errors the document methods can return to bridge
// codes. It runs once per process, whatever the number of DocumentBridges built.
//
// Every ProposalService error (invalid, unknown, already resolved or stale proposal, unknown
// anchor) and ErrNodeIDMismatch wrap ast.ErrValidationFailed. An invalid node id wraps
// fsutil.ErrPathTraversal. A node with no file (not a content node, or deleted) is a bad
// request from the UI, so it is ERR_VALIDATION_FAILED too. A corrupt node file stays
// ERR_INTERNAL: the UI cannot fix it.
func registerDocumentErrors() {
	registerSharedErrors()
	registerDocumentErrorsOnce.Do(func() {
		for _, r := range []struct {
			err  error
			code ErrorCode
		}{
			{workspace.ErrNodeFileMissing, ErrValidationFailed},
		} {
			Register(r.err, r.code)
		}
	})
}

// NewDocumentBridge returns a DocumentBridge over deps and registers the domain errors its
// methods can return with the bridge error mapping. It returns an error when Workspace or Hub
// is nil (a wiring bug, found at startup).
func NewDocumentBridge(deps DocumentDeps) (*DocumentBridge, error) {
	if deps.Workspace == nil || deps.Hub == nil {
		return nil, errMissingDocumentDeps
	}
	registerDocumentErrors()
	return &DocumentBridge{ws: deps.Workspace, hub: deps.Hub}, nil
}

// docs returns the DocStore of the open project, or workspace.ErrProjectNotOpen.
func (b *DocumentBridge) docs() (*workspace.DocStore, error) {
	d := b.ws.Docs()
	if d == nil {
		return nil, workspace.ErrProjectNotOpen
	}
	return d, nil
}

// LoadNodeDocument returns the AST of content node nodeID, as stored in nodes/<nodeID>.ast.json.
// The document is not run through the validator, so a node that names a plugin role that is not
// loaded still opens.
//
// Errors: no project open is ERR_PROJECT_NOT_OPEN; an id that is not a ULID is
// ERR_PATH_TRAVERSAL; a node with no file is ERR_VALIDATION_FAILED; a corrupt file is
// ERR_INTERNAL.
func (b *DocumentBridge) LoadNodeDocument(nodeID string) (*ast.NodeDocument, error) {
	docs, err := b.docs()
	if err != nil {
		return nil, MapError(err)
	}
	doc, err := docs.Load(nodeID)
	if err != nil {
		return nil, MapError(err)
	}
	return &doc, nil
}

// SaveNodeDocument validates doc (02-ast closed schema) and writes it atomically to
// nodes/<doc.nodeId>.ast.json under the exclusive lock of that node only (06-ipc §CONCURRENCY),
// then publishes document:updated {nodeId, originWindowId, revision} with origin
// originWindowID, so the window that saved can ignore its own echo.
//
// The write is a DocStore.Update read-modify-write that replaces the stored document with a
// private copy of doc: it serializes with every other writer of the node (concurrent saves,
// ProposalService) so none is lost half-way, and it never creates a file, so a save that races
// with DeleteNode cannot resurrect the deleted node. The contract carries no base revision, so
// the last save wins; the revision in the event is the exact revision of this write.
//
// Errors: an invalid document is ERR_VALIDATION_FAILED and the file is left untouched; no
// project open is ERR_PROJECT_NOT_OPEN; a nodeId that is not a ULID is ERR_PATH_TRAVERSAL; a
// node with no file is ERR_VALIDATION_FAILED.
func (b *DocumentBridge) SaveNodeDocument(doc ast.NodeDocument, originWindowID string) error {
	end, err := b.beginWrite()
	if err != nil {
		return err
	}
	defer end()
	docs, err := b.docs()
	if err != nil {
		return MapError(err)
	}
	next, err := cloneNodeDocument(doc)
	if err != nil {
		return MapError(fmt.Errorf("bridge: save node %s: %w", doc.NodeID, errors.Join(ast.ErrValidationFailed, err)))
	}

	nodeID := doc.NodeID
	var revision uint64
	_, err = docs.Update(nodeID, func(cur *ast.NodeDocument) error {
		*cur = next
		// The exclusive node lock is held here, so no other save can bump the revision before
		// this write: the write that follows makes it exactly current+1. Revision only takes
		// the store's revision mutex, never a node lock, so calling it here cannot deadlock.
		revision = docs.Revision(nodeID) + 1
		return nil
	})
	if err != nil {
		return MapError(err)
	}
	b.hub.Publish(events.TopicDocumentUpdated, originWindowID, workspace.DocumentUpdatedPayload{
		NodeID:         nodeID,
		OriginWindowID: originWindowID,
		Revision:       revision,
	})
	return nil
}

// ListAllAnchors returns every cross-reference anchor of the open project's content nodes, in
// tree (DFS) order then document order, for the anchor picker. Duplicate anchor ids are all
// listed; preflight PF-REF-005 reports them.
//
// The index is a full snapshot (workspace.BuildAnchorIndex): a missing or corrupt node file fails
// the whole call rather than returning a partial list, like the preflight rule that relies on
// the same walk. A node deleted while the snapshot is taken can make the build see a file that
// is gone; that case is retried once with a fresh manifest.
func (b *DocumentBridge) ListAllAnchors() ([]workspace.AnchorSummary, error) {
	idx, err := b.anchorIndex()
	if err != nil {
		return nil, MapError(err)
	}
	all := idx.All()
	if all == nil {
		all = []workspace.AnchorSummary{}
	}
	return all, nil
}

// ResolveCrossRef resolves the target of a crossRef mark. An unknown node or anchor is not an
// error: the result has exists=false and echoes the requested ids (nodeTitle is set when the
// node is a content node of the project).
func (b *DocumentBridge) ResolveCrossRef(targetNodeID, targetAnchorID string) (*workspace.CrossRefTarget, error) {
	idx, err := b.anchorIndex()
	if err != nil {
		return nil, MapError(err)
	}
	t := idx.Resolve(targetNodeID, targetAnchorID)
	return &t, nil
}

// anchorIndex builds the anchor index of the open project, retrying once when a node file went
// missing during the snapshot (a concurrent DeleteNode).
func (b *DocumentBridge) anchorIndex() (*workspace.AnchorIndex, error) {
	var lastErr error
	for range 2 {
		m, err := b.ws.Active()
		if err != nil {
			return nil, err
		}
		docs, err := b.docs()
		if err != nil {
			return nil, err
		}
		idx, err := workspace.BuildAnchorIndex(*m, docs)
		if err == nil {
			return idx, nil
		}
		if !errors.Is(err, workspace.ErrNodeFileMissing) {
			return nil, err
		}
		lastErr = err
	}
	return nil, lastErr
}

// ResolveAnnotationProposal accepts or rejects the pending EP-06 proposal proposalID of node
// nodeID through workspace.ProposalService and returns the saved document. Accept applies the
// proposed text to the AST; reject only marks the proposal rejected. Both save the node
// atomically and publish document:updated.
//
// The contract signature (06-ipc §DocumentBridge) carries no originWindowID, so the event is
// published with origin "": every window, the caller included, reloads the node.
//
// Errors: an unknown, already resolved or stale proposal is ERR_VALIDATION_FAILED and the file
// is left untouched; no project open is ERR_PROJECT_NOT_OPEN.
func (b *DocumentBridge) ResolveAnnotationProposal(nodeID, proposalID string, accept bool) (*ast.NodeDocument, error) {
	end, err := b.beginWrite()
	if err != nil {
		return nil, err
	}
	defer end()
	docs, err := b.docs()
	if err != nil {
		return nil, MapError(err)
	}
	doc, err := workspace.NewProposalService(docs, b.hub).Resolve(nodeID, proposalID, accept, "")
	if err != nil {
		return nil, MapError(err)
	}
	return doc, nil
}

// cloneNodeDocument returns a deep copy of doc that shares no map or slice with it, through the
// document's own JSON round trip (numbers in attrs stay json.Number).
func cloneNodeDocument(doc ast.NodeDocument) (ast.NodeDocument, error) {
	data, err := json.Marshal(doc)
	if err != nil {
		return ast.NodeDocument{}, err
	}
	var out ast.NodeDocument
	if err := json.Unmarshal(data, &out); err != nil {
		return ast.NodeDocument{}, err
	}
	return out, nil
}
