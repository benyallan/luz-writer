package workspace

import (
	"slices"
	"sync"
)

// NodeLockRegistry hands out one read/write lock per node id (specs/06 §5.1).
//
// Readers (exports, search indexing) take RLock or RLockMany and run in
// parallel. A save takes Lock on its own node only, so it never blocks readers
// or writers of other nodes.
//
// There is no package-level instance: create one per open project with
// NewNodeLockRegistry and inject it where it is needed.
//
// # Lifecycle and Forget
//
// Each entry counts its references: every holder plus every goroutine that is
// waiting to acquire it. The registry mutex guards the map and the counts, and
// it is never held while a goroutine blocks on a node lock.
//
// Forget(id) deletes the entry at once when nobody holds or awaits it. If the
// entry is still referenced, Forget only marks it, and the entry stays in the
// map until its last reference is released. Until then, every new Lock or
// RLock for that id joins the same mutex. A lock that is forgotten and then
// recreated can therefore never yield a second mutex for an id that still has
// a holder or waiter, and two writers can never hold the same node at once.
// After the last release of a forgotten entry, the next acquire creates a
// fresh one.
type NodeLockRegistry struct {
	mu    sync.Mutex
	locks map[string]*nodeLock
}

// nodeLock is one registry entry. refs and forgotten are guarded by
// NodeLockRegistry.mu.
type nodeLock struct {
	rw        sync.RWMutex
	refs      int
	forgotten bool
}

// NewNodeLockRegistry returns an empty registry.
func NewNodeLockRegistry() *NodeLockRegistry {
	return &NodeLockRegistry{locks: make(map[string]*nodeLock)}
}

// RLock takes a shared lock on nodeID. It blocks while a writer holds or awaits
// that node. The returned unlock func is idempotent.
func (r *NodeLockRegistry) RLock(nodeID string) (unlock func()) {
	l := r.acquireRef(nodeID)
	l.rw.RLock()
	return r.onceRelease(nodeID, l, l.rw.RUnlock)
}

// Lock takes an exclusive lock on nodeID only. The returned unlock func is
// idempotent.
func (r *NodeLockRegistry) Lock(nodeID string) (unlock func()) {
	l := r.acquireRef(nodeID)
	l.rw.Lock()
	return r.onceRelease(nodeID, l, l.rw.Unlock)
}

// RLockMany takes shared locks on every id in nodeIDs. The ids are sorted and
// de-duplicated first, so all callers acquire in the same global order and
// cannot deadlock against each other or against pending writers. The input
// slice is not modified. The returned unlock func releases every lock in
// reverse order and is idempotent. An empty input returns a no-op unlock.
func (r *NodeLockRegistry) RLockMany(nodeIDs []string) (unlock func()) {
	ids := slices.Clone(nodeIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)

	unlocks := make([]func(), 0, len(ids))
	for _, id := range ids {
		unlocks = append(unlocks, r.RLock(id))
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for i := len(unlocks) - 1; i >= 0; i-- {
				unlocks[i]()
			}
		})
	}
}

// Forget drops the entry for nodeID after the node is deleted. If the entry is
// held or awaited, removal is deferred until its last reference is released
// (see the type documentation). Forgetting an unknown id is a no-op.
func (r *NodeLockRegistry) Forget(nodeID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.locks[nodeID]
	if !ok {
		return
	}
	if l.refs == 0 {
		delete(r.locks, nodeID)
		return
	}
	l.forgotten = true
}

// acquireRef returns the entry for nodeID, creating it if needed, and counts
// the caller as a reference before it blocks on the node lock.
func (r *NodeLockRegistry) acquireRef(nodeID string) *nodeLock {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.locks[nodeID]
	if !ok {
		l = &nodeLock{}
		r.locks[nodeID] = l
	}
	l.refs++
	return l
}

// onceRelease wraps unlockFn so that the node lock is released and the
// reference dropped exactly once, however often the result is called.
func (r *NodeLockRegistry) onceRelease(nodeID string, l *nodeLock, unlockFn func()) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			unlockFn()
			r.releaseRef(nodeID, l)
		})
	}
}

// releaseRef drops one reference and deletes a forgotten entry once nobody
// holds or awaits it.
func (r *NodeLockRegistry) releaseRef(nodeID string, l *nodeLock) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l.refs--
	if l.refs == 0 && l.forgotten && r.locks[nodeID] == l {
		delete(r.locks, nodeID)
	}
}

// entryCount reports how many entries the registry holds (for tests).
func (r *NodeLockRegistry) entryCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.locks)
}
