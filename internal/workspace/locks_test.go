package workspace

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	blockedWait = 50 * time.Millisecond
	testTimeout = 10 * time.Second
)

// waitOrFail waits for done or fails the test after testTimeout.
func waitOrFail(t *testing.T, done <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatalf("timeout (possible deadlock): %s", what)
	}
}

// acquireAsync runs acquire in a goroutine and closes the returned channel once
// the lock is held. The unlock func is sent on unlockCh.
func acquireAsync(acquire func() func()) (acquired chan struct{}, unlockCh chan func()) {
	acquired = make(chan struct{})
	unlockCh = make(chan func(), 1)
	go func() {
		u := acquire()
		unlockCh <- u
		close(acquired)
	}()
	return acquired, unlockCh
}

func assertBlocked(t *testing.T, acquired <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-acquired:
		t.Fatalf("%s: acquired while it should be blocked", what)
	case <-time.After(blockedWait):
	}
}

func TestReadersOnAProceedWhileWriterHoldsB(t *testing.T) {
	t.Parallel()
	r := NewNodeLockRegistry()
	unlockB := r.Lock("B")
	defer unlockB()

	const readers = 50
	var held sync.WaitGroup
	held.Add(readers)
	release := make(chan struct{})
	var finished sync.WaitGroup
	finished.Add(readers)
	for range readers {
		go func() {
			defer finished.Done()
			unlock := r.RLock("A")
			held.Done()
			<-release // keep holding until all 50 hold A at the same time
			unlock()
		}()
	}
	allHeld := make(chan struct{})
	go func() { held.Wait(); close(allHeld) }()
	waitOrFail(t, allHeld, "50 readers on A while writer holds B")
	close(release)
	done := make(chan struct{})
	go func() { finished.Wait(); close(done) }()
	waitOrFail(t, done, "readers release A")
}

func TestWriterOnAExcludesReadersAndWritersOnA(t *testing.T) {
	t.Parallel()
	r := NewNodeLockRegistry()
	unlockA := r.Lock("A")

	readAcq, readUnlock := acquireAsync(func() func() { return r.RLock("A") })
	writeAcq, writeUnlock := acquireAsync(func() func() { return r.Lock("A") })
	assertBlocked(t, readAcq, "reader on A")
	assertBlocked(t, writeAcq, "second writer on A")

	// Other nodes stay free.
	r.RLock("B")()
	r.Lock("C")()

	unlockA()
	// Exactly one of the two waiters proceeds first; release in turn.
	for range 2 {
		select {
		case <-readAcq:
			readAcq = nil
			(<-readUnlock)()
		case <-writeAcq:
			writeAcq = nil
			(<-writeUnlock)()
		case <-time.After(testTimeout):
			t.Fatal("waiters on A never proceeded")
		}
	}
}

func TestReaderBlocksWriter(t *testing.T) {
	t.Parallel()
	r := NewNodeLockRegistry()
	unlockR := r.RLock("A")
	writeAcq, writeUnlock := acquireAsync(func() func() { return r.Lock("A") })
	assertBlocked(t, writeAcq, "writer on A while reader holds A")
	unlockR()
	waitOrFail(t, writeAcq, "writer after reader released")
	(<-writeUnlock)()
}

func TestUnlockIsIdempotent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		shared  bool // acquire takes a shared lock on A
		acquire func(r *NodeLockRegistry) func()
	}{
		{"Lock", false, func(r *NodeLockRegistry) func() { return r.Lock("A") }},
		{"RLock", true, func(r *NodeLockRegistry) func() { return r.RLock("A") }},
		{"RLockMany", true, func(r *NodeLockRegistry) func() { return r.RLockMany([]string{"A", "B"}) }},
		{"RLockManyEmpty", true, func(r *NodeLockRegistry) func() { return r.RLockMany(nil) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := NewNodeLockRegistry()
			// For shared acquires, a second reader of A is held throughout.
			// A repeated RUnlock would drop its read count, and the writer
			// below would get in while it should still be blocked.
			other := func() {}
			if tc.shared {
				other = r.RLock("A")
			}
			unlock := tc.acquire(r)
			unlock()
			unlock()
			unlock()
			if tc.shared {
				wAcq, wUnlock := acquireAsync(func() func() { return r.Lock("A") })
				assertBlocked(t, wAcq, "writer while the other reader still holds A")
				other()
				waitOrFail(t, wAcq, "writer after other reader released")
				(<-wUnlock)()
			}

			// The registry is still usable and the lock is free.
			done := make(chan struct{})
			go func() { r.Lock("A")(); r.Lock("B")(); close(done) }()
			waitOrFail(t, done, "lock after repeated unlocks")

			// References were dropped exactly once: forgetting now removes
			// every entry.
			r.Forget("A")
			r.Forget("B")
			if n := r.entryCount(); n != 0 {
				t.Fatalf("entries after forget = %d, want 0", n)
			}
		})
	}
}

func TestRLockManySortsAndDeduplicates(t *testing.T) {
	t.Parallel()
	r := NewNodeLockRegistry()
	in := []string{"c", "a", "b", "a", "c"}
	orig := slices.Clone(in)

	unlock := r.RLockMany(in)
	if !slices.Equal(in, orig) {
		t.Fatalf("input slice modified: %v", in)
	}
	// A duplicate RLock with a pending writer would deadlock the caller
	// itself; completing here proves de-duplication. Every id is held.
	for _, id := range []string{"a", "b", "c"} {
		acq, u := acquireAsync(func() func() { return r.Lock(id) })
		assertBlocked(t, acq, "writer on "+id+" while RLockMany holds it")
		defer func() { waitOrFail(t, acq, "writer on "+id); (<-u)() }()
	}
	unlock()
}

// A pending writer on an id must not deadlock an RLockMany that already holds
// an earlier id and is waiting for a later one.
func TestRLockManyNoDeadlockWithPendingWriters(t *testing.T) {
	t.Parallel()
	r := NewNodeLockRegistry()
	unlockB := r.RLock("b") // keeps b busy so the writer below must wait

	wAcq, wUnlock := acquireAsync(func() func() { return r.Lock("b") })
	assertBlocked(t, wAcq, "writer on b")

	manyAcq, manyUnlock := acquireAsync(func() func() { return r.RLockMany([]string{"b", "a"}) })
	// RLockMany holds a and waits behind the pending writer on b.
	assertBlocked(t, manyAcq, "RLockMany behind pending writer")

	unlockB()
	waitOrFail(t, wAcq, "writer on b")
	(<-wUnlock)()
	waitOrFail(t, manyAcq, "RLockMany after writer")
	(<-manyUnlock)()
}

func TestRLockManyNeverDeadlocksAgainstConcurrentLock(t *testing.T) {
	t.Parallel()
	r := NewNodeLockRegistry()
	ids := make([]string, 8)
	for i := range ids {
		ids[i] = fmt.Sprintf("node-%d", i)
	}

	const (
		readers    = 24
		writers    = 8
		iterations = 200
	)
	var wg sync.WaitGroup
	var inWrite [8]atomic.Int32
	var violations atomic.Int32
	for g := range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(g), 1))
			for range iterations {
				set := slices.Clone(ids)
				rng.Shuffle(len(set), func(i, j int) { set[i], set[j] = set[j], set[i] })
				set = set[:1+rng.IntN(len(set))]
				set = append(set, set[0]) // overlapping duplicate
				unlock := r.RLockMany(set)
				for _, id := range set {
					var n int
					fmt.Sscanf(id, "node-%d", &n)
					if inWrite[n].Load() != 0 {
						violations.Add(1)
					}
				}
				unlock()
			}
		}()
	}
	for g := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewPCG(uint64(g), 2))
			for range iterations {
				n := rng.IntN(len(ids))
				unlock := r.Lock(ids[n])
				inWrite[n].Add(1)
				inWrite[n].Add(-1)
				unlock()
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	waitOrFail(t, done, "RLockMany vs concurrent Lock")
	if v := violations.Load(); v != 0 {
		t.Fatalf("%d reads overlapped a write", v)
	}
}

func TestForgetIdleRemovesEntry(t *testing.T) {
	t.Parallel()
	r := NewNodeLockRegistry()
	r.Lock("A")()
	r.RLock("B")()
	if n := r.entryCount(); n != 2 {
		t.Fatalf("entries = %d, want 2", n)
	}
	r.Forget("A")
	r.Forget("missing") // no-op
	if n := r.entryCount(); n != 1 {
		t.Fatalf("entries after Forget(A) = %d, want 1", n)
	}
}

func TestForgetWhileHeldDefersRemovalAndKeepsExclusion(t *testing.T) {
	t.Parallel()
	r := NewNodeLockRegistry()
	unlockA := r.Lock("A")
	r.Forget("A")
	if n := r.entryCount(); n != 1 {
		t.Fatalf("entry removed while held: entries = %d, want 1", n)
	}

	// The node is "recreated" with the same id: the new writer must still be
	// excluded by the original holder.
	wAcq, wUnlock := acquireAsync(func() func() { return r.Lock("A") })
	assertBlocked(t, wAcq, "writer on forgotten-but-held A")
	r.Forget("A") // forgetting again while awaited is also safe

	unlockA()
	waitOrFail(t, wAcq, "writer after original holder released")
	if n := r.entryCount(); n != 1 {
		t.Fatalf("entry removed while the new writer holds it: entries = %d", n)
	}
	(<-wUnlock)()
	if n := r.entryCount(); n != 0 {
		t.Fatalf("forgotten entry not removed after last release: entries = %d", n)
	}

	// A fresh acquire after removal creates a new, working entry.
	r.Lock("A")()
	if n := r.entryCount(); n != 1 {
		t.Fatalf("entries after re-create = %d, want 1", n)
	}
}

// Writers and readers on one id race with a goroutine that keeps forgetting
// it. At no point may two writers, or a writer and a reader, overlap.
func TestForgetUnderContentionNeverAllowsTwoWriters(t *testing.T) {
	t.Parallel()
	r := NewNodeLockRegistry()
	const (
		writers    = 16
		readers    = 8
		iterations = 300
	)
	var writing, reading atomic.Int32
	var violations atomic.Int32
	stop := make(chan struct{})
	forgetDone := make(chan struct{})
	go func() {
		defer close(forgetDone)
		for {
			select {
			case <-stop:
				return
			default:
				r.Forget("A")
			}
		}
	}()

	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range iterations {
				unlock := r.Lock("A")
				if writing.Add(1) != 1 || reading.Load() != 0 {
					violations.Add(1)
				}
				writing.Add(-1)
				unlock()
			}
		}()
	}
	for range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range iterations {
				unlock := r.RLockMany([]string{"A"})
				reading.Add(1)
				if writing.Load() != 0 {
					violations.Add(1)
				}
				reading.Add(-1)
				unlock()
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	waitOrFail(t, done, "Forget under contention")
	close(stop)
	<-forgetDone
	if v := violations.Load(); v != 0 {
		t.Fatalf("%d exclusion violations", v)
	}
	r.Forget("A")
	if n := r.entryCount(); n != 0 {
		t.Fatalf("entries after final Forget = %d, want 0", n)
	}
}

func TestRegistriesAreIndependent(t *testing.T) {
	t.Parallel()
	r1, r2 := NewNodeLockRegistry(), NewNodeLockRegistry()
	unlock := r1.Lock("A")
	defer unlock()
	done := make(chan struct{})
	go func() { r2.Lock("A")(); close(done) }()
	waitOrFail(t, done, "second registry is not shared")
}
