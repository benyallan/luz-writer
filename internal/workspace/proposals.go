package workspace

import (
	"errors"
	"fmt"
	"sync"
	"unicode/utf8"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/events"
)

// AnnotationProposal is an EP-06 plugin suggestion. Per D-31 a proposal IS an ast.Annotation
// with Kind "suggestion" and the OriginalText, ProposedText, Rationale and Status fields set. It
// is stored in NodeDocument.annotations[] under layer "plugin:<plugin-id>", so it never enters
// doc.content and is never emitted to TeX or EPUB.
type AnnotationProposal = ast.Annotation

// proposalLayerPrefix starts the layer of every plugin proposal: "plugin:<plugin-id>".
const proposalLayerPrefix = "plugin:"

// Errors of ProposalService. Each wraps ast.ErrValidationFailed, so the bridge maps them to
// ERR_VALIDATION_FAILED. A stale proposal returns ast.ErrStaleAnchorText and an unknown anchor
// returns ast.ErrAnchorNotFound; both wrap ast.ErrValidationFailed too.
var (
	// ErrInvalidProposal means the proposal is not a well-formed EP-06 suggestion.
	ErrInvalidProposal = fmt.Errorf("workspace: invalid annotation proposal: %w", ast.ErrValidationFailed)
	// ErrProposalExists means the node already holds an annotation with the proposal's id.
	ErrProposalExists = fmt.Errorf("workspace: annotation id already in use: %w", ast.ErrValidationFailed)
	// ErrProposalNotFound means the node holds no suggestion annotation with the given id.
	ErrProposalNotFound = fmt.Errorf("workspace: annotation proposal not found: %w", ast.ErrValidationFailed)
	// ErrProposalResolved means the proposal was already accepted or rejected.
	ErrProposalResolved = fmt.Errorf("workspace: annotation proposal already resolved: %w", ast.ErrValidationFailed)
)

// ProposalAddedPayload is the payload of plugin:proposal-added (06-ipc §EVENTHUB).
type ProposalAddedPayload struct {
	NodeID   string             `json:"nodeId"`
	Proposal AnnotationProposal `json:"proposal"`
}

// DocumentUpdatedPayload is the payload of document:updated (06-ipc §EVENTHUB).
type DocumentUpdatedPayload struct {
	NodeID         string `json:"nodeId"`
	OriginWindowID string `json:"originWindowId"`
	Revision       uint64 `json:"revision"`
}

// ProposalService stores EP-06 proposals in node documents and applies or discards them on the
// user's decision. Plugins never overwrite the AST: Add only appends an annotation, and only
// Resolve with accept=true changes doc.content.
//
// Every node read and write goes through the DocStore, which takes the node lock and writes
// atomically. DocStore has no read-modify-write operation and its methods must not be called
// while holding a NodeLockRegistry lock, so the service serialises its own Load→change→Save
// sequences per node with an internal mutex. Operations on different nodes run in parallel.
type ProposalService struct {
	store *DocStore
	hub   *events.Hub

	mu    sync.Mutex // guards nodes
	nodes map[string]*proposalNodeMu
}

type proposalNodeMu struct {
	mu   sync.Mutex
	refs int
}

// NewProposalService returns a service that reads and writes nodes through store and publishes
// events on hub.
func NewProposalService(store *DocStore, hub *events.Hub) *ProposalService {
	return &ProposalService{store: store, hub: hub, nodes: make(map[string]*proposalNodeMu)}
}

// lockNode serialises proposal operations on nodeID. The entry is dropped when its last user
// unlocks, so the map does not grow with the number of nodes ever touched.
func (s *ProposalService) lockNode(nodeID string) (unlock func()) {
	s.mu.Lock()
	n := s.nodes[nodeID]
	if n == nil {
		n = &proposalNodeMu{}
		s.nodes[nodeID] = n
	}
	n.refs++
	s.mu.Unlock()

	n.mu.Lock()
	return func() {
		n.mu.Unlock()
		s.mu.Lock()
		n.refs--
		if n.refs == 0 {
			delete(s.nodes, nodeID)
		}
		s.mu.Unlock()
	}
}

// Add validates p and stores it in nodeID's annotations with status pending, then publishes
// plugin:proposal-added with origin "" (the proposal comes from a plugin, not a window).
//
// p must have Kind "suggestion", AuthorType "plugin", a non-empty ID and AuthorID, Layer
// "plugin:<AuthorID>", a non-empty OriginalText and Status "" or "pending". The anchor must
// exist in the node (ast.ErrAnchorNotFound) and the text after it must equal OriginalText
// (ast.ErrStaleAnchorText). An id already used by another annotation of the node is
// rejected with ErrProposalExists.
func (s *ProposalService) Add(nodeID string, p AnnotationProposal) error {
	if err := checkProposal(p); err != nil {
		return err
	}
	p.Status = ast.StatusPending
	p.Resolved = false

	unlock := s.lockNode(nodeID)
	defer unlock()

	doc, err := s.store.Load(nodeID)
	if err != nil {
		return err
	}
	for _, a := range doc.Annotations {
		if a.ID == p.ID {
			return fmt.Errorf("%w: %q in node %s", ErrProposalExists, p.ID, nodeID)
		}
	}
	got, err := ast.TextAfterAnchor(&doc, p.AnchorID, utf8.RuneCountInString(p.OriginalText))
	if err != nil {
		return fmt.Errorf("workspace: add proposal %q: %w", p.ID, err)
	}
	if got != p.OriginalText {
		return fmt.Errorf("workspace: add proposal %q: %w: anchor %q", p.ID, ast.ErrStaleAnchorText, p.AnchorID)
	}

	doc.Annotations = append(doc.Annotations, p)
	if _, err := s.store.Save(doc); err != nil {
		return err
	}
	s.hub.Publish(events.TopicPluginProposalAdded, "", ProposalAddedPayload{NodeID: nodeID, Proposal: p})
	return nil
}

// Resolve accepts or rejects the pending proposal proposalID of nodeID and returns the saved
// document.
//
// Accept replaces the anchored text with ProposedText (ast.ReplaceAfterAnchor: the new text keeps
// the marks of the first replaced rune) and sets status accepted. Reject sets status rejected and
// leaves doc.content untouched. Both mark the annotation resolved, save the node atomically and
// publish document:updated with origin, since the node file changed.
//
// A stale proposal (the anchored text no longer equals OriginalText) returns an error wrapping
// ast.ErrStaleAnchorText and leaves the file untouched; the proposal stays pending. An unknown id
// returns ErrProposalNotFound and an accepted or rejected one ErrProposalResolved.
func (s *ProposalService) Resolve(nodeID, proposalID string, accept bool, origin string) (*ast.NodeDocument, error) {
	unlock := s.lockNode(nodeID)
	defer unlock()

	doc, err := s.store.Load(nodeID)
	if err != nil {
		return nil, err
	}
	idx := -1
	for i, a := range doc.Annotations {
		if a.ID == proposalID && a.Kind == ast.KindSuggestion {
			idx = i
			break
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("%w: %q in node %s", ErrProposalNotFound, proposalID, nodeID)
	}
	p := doc.Annotations[idx]
	if p.Status != "" && p.Status != ast.StatusPending {
		return nil, fmt.Errorf("%w: %q is %s", ErrProposalResolved, proposalID, p.Status)
	}

	if accept {
		if err := ast.ReplaceAfterAnchor(&doc, p.AnchorID, p.OriginalText, p.ProposedText); err != nil {
			return nil, fmt.Errorf("workspace: accept proposal %q: %w", proposalID, err)
		}
		p.Status = ast.StatusAccepted
	} else {
		p.Status = ast.StatusRejected
	}
	p.Resolved = true
	doc.Annotations[idx] = p

	rev, err := s.store.Save(doc)
	if err != nil {
		return nil, err
	}
	s.hub.Publish(events.TopicDocumentUpdated, origin, DocumentUpdatedPayload{
		NodeID: nodeID, OriginWindowID: origin, Revision: rev,
	})
	return &doc, nil
}

// checkProposal checks the fields of a proposal submitted by a plugin.
func checkProposal(p AnnotationProposal) error {
	var errs []error
	fail := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if p.ID == "" {
		fail("id must not be empty")
	}
	if p.Kind != ast.KindSuggestion {
		fail("kind must be %q, got %q", ast.KindSuggestion, p.Kind)
	}
	if p.AuthorType != ast.AuthorTypePlugin {
		fail("authorType must be %q, got %q", ast.AuthorTypePlugin, p.AuthorType)
	}
	if p.AuthorID == "" {
		fail("authorId must not be empty")
	} else if p.Layer != proposalLayerPrefix+p.AuthorID {
		fail("layer must be %q, got %q", proposalLayerPrefix+p.AuthorID, p.Layer)
	}
	if p.AnchorID == "" {
		fail("anchorId must not be empty")
	}
	if p.OriginalText == "" {
		fail("originalText must not be empty")
	}
	if p.Status != "" && p.Status != ast.StatusPending {
		fail("status of a new proposal must be %q, got %q", ast.StatusPending, p.Status)
	}
	if len(errs) > 0 {
		return fmt.Errorf("%w: %w", ErrInvalidProposal, errors.Join(errs...))
	}
	return nil
}
