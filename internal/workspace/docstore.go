package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"sync"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/platform/ids"
)

// nodesDir is the project subdirectory that holds node documents (I-02, I-WS-03).
const nodesDir = "nodes"

// nodeFileSuffix completes a node file name: nodes/<nodeID>.ast.json.
const nodeFileSuffix = ".ast.json"

// ErrNodeFileMissing is returned when nodes/<id>.ast.json does not exist. It also wraps
// fs.ErrNotExist, so errors.Is(err, fs.ErrNotExist) holds as well.
var ErrNodeFileMissing = fmt.Errorf("workspace: node file missing: %w", fs.ErrNotExist)

// ErrNodeFileExists is returned by Create when the node file is already on disk.
var ErrNodeFileExists = fmt.Errorf("workspace: node file already exists: %w", fs.ErrExist)

// ErrInvalidNodeID is returned when a node id is not a canonical ULID. Node ids name files, so a
// non-ULID id (such as "../evil") is treated as a path injection attempt: the error wraps
// fsutil.ErrPathTraversal and the bridge maps it to ERR_PATH_TRAVERSAL.
var ErrInvalidNodeID = fmt.Errorf("workspace: invalid node id: %w", fsutil.ErrPathTraversal)

// ErrNodeFileCorrupt is returned by Load when the node file is not a decodable node document. The
// decode error is joined to it, so both remain visible to errors.Is and errors.As.
var ErrNodeFileCorrupt = errors.New("workspace: node file is corrupt")

// ErrNodeIDMismatch is returned when doc.NodeID differs from the id of the file it is stored in.
// It wraps ast.ErrValidationFailed, so the bridge maps it to ERR_VALIDATION_FAILED.
var ErrNodeIDMismatch = fmt.Errorf("workspace: document nodeId does not match its file: %w", ast.ErrValidationFailed)

// ErrRevisionConflict is returned by SaveIfRevision when the node's current revision differs from
// the revision the caller based its document on: another writer saved the node in between, and
// writing would silently discard that save. The file is left untouched. The caller should reload
// the node (Load and Revision), merge or ask the user, and retry.
var ErrRevisionConflict = errors.New("workspace: node revision conflict")

// DocStore is the only component that reads and writes nodes/<id>.ast.json (I-WS-03).
//
// Every access to a node file goes through the per-node locks of a NodeLockRegistry
// (specs/06 §5): Load takes RLock on that node, Save, Create and Delete take Lock on that node
// only, so documents of different nodes are read and written in parallel. Writes use
// fsutil.WriteJSONAtomicInRoot, so readers always see a complete file.
//
// Every file access goes through the project's *os.Root, which the OS enforces at each open: a
// symlink put in place of nodes/ or of a node file cannot redirect it out of the project, also when
// it appears between two steps (LW-142). Such an access fails with fsutil.ErrPathTraversal. The
// owner of the root closes it; from then on every method that reads or writes a file fails with an
// error wrapping os.ErrClosed, and a write cut off by it leaves the stored file as it was (its temp
// file is swept when the project is opened again).
//
// A DocStore never holds more than one node lock at a time and never re-enters a lock it holds.
//
// # Read-modify-write
//
// A Load followed by a Save is not atomic: another Save of the same node can land in between and
// be lost. Writers that derive a document from the stored one use Update, which loads, changes,
// validates and saves under one exclusive node lock. Writers that receive a whole document built
// from an earlier Load use SaveIfRevision or, when the file must already exist, ReplaceIfRevision
// (the DocumentBridge, LW-195): an optimistic check that refuses the write with
// ErrRevisionConflict when the node was saved since that Load. Neither
// method takes a second lock, so the LW-015 lock order (one node lock at a time, no re-entry) is
// unchanged.
//
// Revisions are kept in memory, per node, for the lifetime of the store: they start at the store's
// first revision (0, or what startRevisionsAt set) and
// every successful write (Save, SaveIfRevision, Update, Replace, ReplaceIfRevision) and every Delete increments them
// by one. Delete counts so that a node deleted and later restored under the same id never
// returns to a revision a client may still hold from its earlier life (no ABA, LW-193); the
// entry of a deleted node is kept for that. They are not persisted. Service gives every project it
// opens a higher range (LW-256), so a window that still holds a revision from before a project was
// closed and reopened never matches a new one. Opening the active project again keeps the locks and
// the counts (takeOver) and only moves the range, so a save still running then is not lost (LW-284).
// Publishing
// document:updated with the revision is the bridge's job (LW-078), not the store's.
type DocStore struct {
	root  *os.Root
	locks *NodeLockRegistry
	roles ast.RoleCatalog
	revs  *revisions
}

// revisions counts the writes of each node. The stores of a project that was opened again while it
// was open share one, together with their NodeLockRegistry (LW-284).
type revisions struct {
	mu     sync.Mutex
	first  uint64 // revision of a node not written yet
	writes map[string]uint64
}

// current returns the revision of nodeID.
func (r *revisions) current(nodeID string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.first + r.writes[nodeID]
}

// bump counts one write of nodeID and returns its new revision.
func (r *revisions) bump(nodeID string) uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.writes[nodeID]++
	return r.first + r.writes[nodeID]
}

// startAt moves every node to the range of revisions that starts at first.
func (r *revisions) startAt(first uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.first = first
}

// NewDocStore returns a store for the project whose directory is open as root; it never closes root.
// locks must be the registry shared by every reader and writer of the project. A nil roles validates
// against ast.CoreRoles.
func NewDocStore(root *os.Root, locks *NodeLockRegistry, roles ast.RoleCatalog) *DocStore {
	if roles == nil {
		roles = ast.CoreRoles{}
	}
	return &DocStore{
		root:  root,
		locks: locks,
		roles: roles,
		revs:  &revisions{writes: make(map[string]uint64)},
	}
}

// revisionRange is how many revisions each project opened by a Service gets. A node is not written
// 2^32 times in one session, and 2^21 projects fit below 2^53, the largest integer the frontend
// (JavaScript) holds exactly.
const revisionRange = 1 << 32

// startRevisionsAt makes first the revision of every node not written yet, and moves the others
// up with it. A write that is running keeps its node lock and returns a revision of the new range.
func (s *DocStore) startRevisionsAt(first uint64) { s.revs.startAt(first) }

// takeOver makes s use the locks and revisions of prev, a store of the same directory whose writes
// may still be running, so that the two never write a node at the same time or accept documents
// based on the same revision. It must be called before s is shared.
func (s *DocStore) takeOver(prev *DocStore) {
	s.locks = prev.locks
	s.revs = prev.revs
}

// Load reads and decodes nodes/<nodeID>.ast.json under a shared lock on nodeID, released before
// decoding. It returns an error wrapping ErrNodeFileMissing when the file does not exist,
// ErrInvalidNodeID when nodeID is not a ULID, ErrNodeFileCorrupt when the file does not decode,
// ErrNodeIDMismatch when the stored nodeId differs from nodeID and ast.ErrValidationFailed when
// the document is nested deeper than ast.MaxNestingDepth (LW-253). Load does not run the rest of
// the schema validator: a document that was valid when saved may name a plugin role that is not
// loaded now, and it must still open.
func (s *DocStore) Load(nodeID string) (ast.NodeDocument, error) {
	if err := checkNodeID(nodeID); err != nil {
		return ast.NodeDocument{}, err
	}

	unlock := s.locks.RLock(nodeID)
	data, err := s.readNode(nodeID)
	unlock()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// No such node: drop the lock entry this call created so lookups of absent ids
			// do not grow the registry. Forget defers if anyone else holds or awaits it.
			s.locks.Forget(nodeID)
		}
		return ast.NodeDocument{}, missingOr(nodeID, "read", err)
	}

	return decodeNode(nodeID, data)
}

// LoadWithRevision is Load that also returns the node's revision, read under the same shared
// lock as the file (LW-193): no write can land between the two, so the revision is exactly the
// one of the returned document, and the caller can pass it to SaveIfRevision without the
// "read Revision before Load" rule. Errors are those of Load.
func (s *DocStore) LoadWithRevision(nodeID string) (*ast.NodeDocument, uint64, error) {
	if err := checkNodeID(nodeID); err != nil {
		return nil, 0, err
	}

	unlock := s.locks.RLock(nodeID)
	data, err := s.readNode(nodeID)
	rev := s.Revision(nodeID)
	unlock()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.locks.Forget(nodeID)
		}
		return nil, 0, missingOr(nodeID, "read", err)
	}

	doc, err := decodeNode(nodeID, data)
	if err != nil {
		return nil, 0, err
	}
	return &doc, rev, nil
}

// decodeNode decodes the bytes of nodes/<nodeID>.ast.json and checks the stored nodeId and the
// nesting depth: Save refuses a deeper document, and the code that reads one is recursive.
func decodeNode(nodeID string, data []byte) (ast.NodeDocument, error) {
	var doc ast.NodeDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return ast.NodeDocument{}, fmt.Errorf("workspace: decode node %s: %w", nodeID, errors.Join(ErrNodeFileCorrupt, err))
	}
	if doc.NodeID != nodeID {
		return ast.NodeDocument{}, fmt.Errorf("workspace: node file %s holds nodeId %q: %w", nodeID, doc.NodeID, ErrNodeIDMismatch)
	}
	if err := ast.CheckNesting(doc); err != nil {
		return ast.NodeDocument{}, fmt.Errorf("workspace: node %s: %w", nodeID, err)
	}
	return doc, nil
}

// Save validates doc, then writes it atomically to nodes/<doc.NodeID>.ast.json under an exclusive
// lock on that node only, and returns the node's new revision. The file name comes from
// doc.NodeID, which must be a ULID. A document that fails validation is rejected before any lock
// is taken and the file on disk is left untouched; the error wraps ast.ErrValidationFailed.
// Save creates the file if it does not exist yet.
func (s *DocStore) Save(doc ast.NodeDocument) (revision uint64, err error) {
	if err := checkNodeID(doc.NodeID); err != nil {
		return 0, err
	}
	if err := ast.Validate(doc, s.roles); err != nil {
		return 0, fmt.Errorf("workspace: save node %s: %w", doc.NodeID, err)
	}

	unlock := s.locks.Lock(doc.NodeID)
	defer unlock()
	return s.writeLocked(doc)
}

// SaveIfRevision saves doc like Save, but only if nodeID's current revision still equals
// expectedRevision, the revision of the document the caller edited: the revision returned by
// LoadWithRevision or by the caller's previous save of the node. (With plain Load, read Revision
// BEFORE the Load: read after, it may already count a save the loaded document does not
// contain, and the check would then pass on a stale document.) The check and the write run under
// one exclusive lock on nodeID, so no other save can land between them. On success the node's new
// revision is expectedRevision+1, or higher when the project was opened again meanwhile (LW-284).
//
// It returns ErrRevisionConflict, and leaves the file untouched, when the revision differs;
// ErrNodeIDMismatch when doc.NodeID is not nodeID; and an error wrapping ast.ErrValidationFailed,
// checked before any lock is taken, when doc is invalid. A nil doc is invalid.
//
// doc is copied once on entry (LW-193): the copy is what is validated and written, so a caller
// changing *doc meanwhile cannot get unvalidated content written.
//
// Revisions live in memory, so a revision only identifies a document within one store. A Delete
// bumps the revision, so a revision from before a delete never matches after a restore.
func (s *DocStore) SaveIfRevision(nodeID string, doc *ast.NodeDocument, expectedRevision uint64) error {
	if err := checkNodeID(nodeID); err != nil {
		return err
	}
	if doc == nil {
		return fmt.Errorf("workspace: save node %s: nil document: %w", nodeID, ast.ErrValidationFailed)
	}
	own, err := cloneDocument(*doc)
	if err != nil {
		return fmt.Errorf("workspace: save node %s: %w", nodeID, errors.Join(ast.ErrValidationFailed, err))
	}
	if own.NodeID != nodeID {
		return fmt.Errorf("workspace: save node %s holding nodeId %q: %w", nodeID, own.NodeID, ErrNodeIDMismatch)
	}
	if err := ast.Validate(own, s.roles); err != nil {
		return fmt.Errorf("workspace: save node %s: %w", nodeID, err)
	}

	unlock := s.locks.Lock(nodeID)
	defer unlock()

	if current := s.Revision(nodeID); current != expectedRevision {
		return fmt.Errorf("workspace: save node %s: at revision %d, caller expected %d: %w",
			nodeID, current, expectedRevision, ErrRevisionConflict)
	}
	_, err = s.writeLocked(own)
	return err
}

// Replace overwrites nodes/<doc.NodeID>.ast.json with doc, which must be valid, under an
// exclusive lock on that node, and returns the node's new revision (LW-193). Unlike Update it
// does not read or decode the stored file, so it can overwrite a corrupt one; unlike Save it
// never creates a file: a missing node fails with ErrNodeFileMissing, so a write racing with
// Delete cannot resurrect the node. doc is copied once on entry and the copy is validated and
// written. Errors otherwise as Save.
func (s *DocStore) Replace(doc ast.NodeDocument) (uint64, error) {
	return s.replace(doc, nil)
}

// ReplaceIfRevision is Replace, but only if the node's current revision still equals
// expectedRevision, the revision of the document the caller edited (LW-195). The check and the
// write run under one exclusive lock on the node, so no other write can land between them.
//
// When the revision differs it returns ErrRevisionConflict together with the node's current
// revision, and the file is left untouched.
func (s *DocStore) ReplaceIfRevision(doc ast.NodeDocument, expectedRevision uint64) (uint64, error) {
	return s.replace(doc, &expectedRevision)
}

// replace is Replace, with the revision check of ReplaceIfRevision when expected is not nil.
func (s *DocStore) replace(doc ast.NodeDocument, expected *uint64) (uint64, error) {
	if err := checkNodeID(doc.NodeID); err != nil {
		return 0, err
	}
	nodeID := doc.NodeID
	own, err := cloneDocument(doc)
	if err != nil {
		return 0, fmt.Errorf("workspace: replace node %s: %w", nodeID, errors.Join(ast.ErrValidationFailed, err))
	}
	if err := ast.Validate(own, s.roles); err != nil {
		return 0, fmt.Errorf("workspace: replace node %s: %w", nodeID, err)
	}

	unlock := s.locks.Lock(nodeID)
	defer unlock()

	if _, err := s.root.Lstat(nodeFile(nodeID)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.locks.Forget(nodeID)
		}
		return 0, missingOr(nodeID, "replace", err)
	}
	if current := s.Revision(nodeID); expected != nil && current != *expected {
		return current, fmt.Errorf("workspace: replace node %s: at revision %d, caller expected %d: %w",
			nodeID, current, *expected, ErrRevisionConflict)
	}
	return s.writeLocked(own)
}

// cloneDocument returns a deep copy of doc that shares no memory with it, through its JSON form
// (the form that is written), so validating and writing the copy writes what was validated.
func cloneDocument(doc ast.NodeDocument) (ast.NodeDocument, error) {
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

// Update runs a read-modify-write of nodeID under one exclusive lock on that node: it reads and
// decodes the stored document, calls fn on that private copy, validates the result and writes it
// atomically, then returns the saved document. No other Save, SaveIfRevision, Update, Create or
// Delete of nodeID can run between the read and the write, so no update is lost; loads of nodeID
// wait until Update returns.
//
// fn receives a fresh copy decoded from disk that shares no memory with any other caller. If fn
// returns an error, Update writes nothing and returns that error unchanged. fn must not change
// doc.NodeID (ErrNodeIDMismatch) and must leave a valid document (an error wrapping
// ast.ErrValidationFailed); in both cases nothing is written.
//
// fn runs while the node lock is held: it must be short, must not block on I/O it does not own,
// and must not call any DocStore or NodeLockRegistry method for nodeID, which would deadlock.
//
// Update fails like Load when nodeID is not a ULID, the file is missing or corrupt, or the
// stored nodeId differs. A missing file is not created: use Create first.
func (s *DocStore) Update(nodeID string, fn func(*ast.NodeDocument) error) (*ast.NodeDocument, error) {
	doc, _, err := s.UpdateWithRevision(nodeID, fn)
	return doc, err
}

// UpdateWithRevision is Update that also returns the node's new revision, taken under the same
// lock as the write (LW-193), so callers can publish document:updated with the exact revision of
// their write without calling Revision from fn.
func (s *DocStore) UpdateWithRevision(nodeID string, fn func(*ast.NodeDocument) error) (*ast.NodeDocument, uint64, error) {
	if err := checkNodeID(nodeID); err != nil {
		return nil, 0, err
	}
	if fn == nil {
		return nil, 0, fmt.Errorf("workspace: update node %s: nil update function", nodeID)
	}

	unlock := s.locks.Lock(nodeID)
	defer unlock()

	data, err := s.readNode(nodeID)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Same as Load: absent ids must not grow the registry. The entry is held by this
			// call, so Forget only marks it and the removal happens on unlock.
			s.locks.Forget(nodeID)
		}
		return nil, 0, missingOr(nodeID, "update", err)
	}
	doc, err := decodeNode(nodeID, data)
	if err != nil {
		return nil, 0, err
	}

	if err := fn(&doc); err != nil {
		return nil, 0, err
	}
	if doc.NodeID != nodeID {
		return nil, 0, fmt.Errorf("workspace: update node %s: update changed nodeId to %q: %w", nodeID, doc.NodeID, ErrNodeIDMismatch)
	}
	if err := ast.Validate(doc, s.roles); err != nil {
		return nil, 0, fmt.Errorf("workspace: update node %s: %w", nodeID, err)
	}
	rev, err := s.writeLocked(doc)
	if err != nil {
		return nil, 0, err
	}
	return &doc, rev, nil
}

// writeLocked writes a validated doc to its node file and bumps the node's revision. The caller
// must hold the exclusive lock on doc.NodeID.
func (s *DocStore) writeLocked(doc ast.NodeDocument) (revision uint64, err error) {
	if err := s.ensureNodesDir(); err != nil {
		return 0, err
	}
	if err := fsutil.WriteJSONAtomicInRoot(s.root, nodeFile(doc.NodeID), doc); err != nil {
		return 0, fmt.Errorf("workspace: save node %s: %w", doc.NodeID, err)
	}
	return s.revs.bump(doc.NodeID), nil
}

// Create writes ast.NewEmptyDocument(nodeID) to a new nodes/<nodeID>.ast.json under an exclusive
// lock on nodeID. It fails with ErrNodeFileExists rather than overwrite an existing document.
// Create does not change the node's revision.
func (s *DocStore) Create(nodeID string) error {
	if err := checkNodeID(nodeID); err != nil {
		return err
	}

	unlock := s.locks.Lock(nodeID)
	defer unlock()

	file := nodeFile(nodeID)
	if _, err := s.root.Lstat(file); err == nil {
		return fmt.Errorf("workspace: create node %s: %w", nodeID, ErrNodeFileExists)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("workspace: create node %s: %w", nodeID, fsutil.AsTraversal(err, file))
	}
	if err := s.ensureNodesDir(); err != nil {
		return err
	}
	if err := fsutil.WriteJSONAtomicInRoot(s.root, file, ast.NewEmptyDocument(nodeID)); err != nil {
		return fmt.Errorf("workspace: create node %s: %w", nodeID, err)
	}
	return nil
}

// Delete removes nodes/<nodeID>.ast.json under an exclusive lock on nodeID, bumps the node's
// revision (so a client's revision from before the delete never matches again) and then forgets the node's lock entry (the registry defers the removal until the last
// holder or waiter releases it). It returns an error wrapping ErrNodeFileMissing when the file
// does not exist.
func (s *DocStore) Delete(nodeID string) error {
	if err := checkNodeID(nodeID); err != nil {
		return err
	}

	unlock := s.locks.Lock(nodeID)
	defer unlock()

	if err := s.root.Remove(nodeFile(nodeID)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			s.locks.Forget(nodeID)
		}
		return missingOr(nodeID, "delete", err)
	}

	// Bump, not drop: see DocStore (no revision ABA after a restore).
	s.revs.bump(nodeID)

	s.locks.Forget(nodeID)
	return nil
}

// Revision returns the current revision of nodeID: the store's first revision plus the number of
// successful writes and deletes of nodeID since the store was created.
func (s *DocStore) Revision(nodeID string) uint64 {
	return s.revs.current(nodeID)
}

// checkNodeID rejects a nodeID that is not a canonical ULID. It touches no file and takes no lock,
// so every method calls it first.
func checkNodeID(nodeID string) error {
	if !ids.IsValid(nodeID) {
		return fmt.Errorf("workspace: node id %q: %w", nodeID, ErrInvalidNodeID)
	}
	return nil
}

// nodeFile returns nodes/<nodeID>.ast.json, relative to the project root. nodeID must have passed
// checkNodeID.
func nodeFile(nodeID string) string { return path.Join(nodesDir, nodeID+nodeFileSuffix) }

// readNode reads the node file. The caller must hold at least RLock on nodeID.
func (s *DocStore) readNode(nodeID string) ([]byte, error) {
	return s.root.ReadFile(nodeFile(nodeID))
}

// ensureNodesDir creates nodes/ if it is missing.
func (s *DocStore) ensureNodesDir() error {
	// Stat first: for a symlink out of the project, MkdirAll says only that the name exists.
	_, err := s.root.Stat(nodesDir)
	if errors.Is(err, fs.ErrNotExist) {
		err = s.root.MkdirAll(nodesDir, 0o755)
	}
	if err != nil {
		return fmt.Errorf("workspace: nodes dir: %w", fsutil.AsTraversal(err, nodesDir))
	}
	return nil
}

// missingOr maps a not-exist error to ErrNodeFileMissing and wraps any other error as is.
func missingOr(nodeID, op string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("workspace: %s node %s: %w", op, nodeID, ErrNodeFileMissing)
	}
	return fmt.Errorf("workspace: %s node %s: %w", op, nodeID, fsutil.AsTraversal(err, nodeFile(nodeID)))
}
