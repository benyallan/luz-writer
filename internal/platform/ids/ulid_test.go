package ids_test

import (
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/benyallan/luz-writer/internal/platform/ids"
)

func fixedClock(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

func TestGenerator_InjectedClock_SetsTimestamp(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 6, 12, 30, 45, 123_000_000, time.UTC)
	g := ids.NewGenerator(fixedClock(at))

	id := g.New()
	if !ids.IsValid(id) {
		t.Fatalf("IsValid(%q) = false", id)
	}
	parsed, err := ulid.ParseStrict(id)
	if err != nil {
		t.Fatalf("ParseStrict(%q): %v", id, err)
	}
	if got, want := parsed.Time(), ulid.Timestamp(at); got != want {
		t.Fatalf("timestamp = %d, want %d", got, want)
	}
}

func TestGenerator_SameMillisecond_StrictlyIncreasing(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g := ids.NewGenerator(fixedClock(at))

	prev := g.New()
	for i := 0; i < 5000; i++ {
		next := g.New()
		if next <= prev {
			t.Fatalf("id %d: %q <= previous %q", i, next, prev)
		}
		parsed := ulid.MustParseStrict(next)
		if parsed.Time() != ulid.Timestamp(at) {
			t.Fatalf("id %d: timestamp changed to %d", i, parsed.Time())
		}
		prev = next
	}
}

func TestGenerator_ClockMovesBackwards_StaysIncreasing(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	times := []time.Time{
		base,
		base.Add(5 * time.Millisecond),
		base.Add(-time.Hour),
		base.Add(time.Millisecond),
		base.Add(10 * time.Millisecond),
	}
	var mu sync.Mutex
	i := 0
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		tm := times[i%len(times)]
		i++
		return tm
	}
	g := ids.NewGenerator(clock)

	prev := g.New()
	for n := 1; n < 50; n++ {
		next := g.New()
		if next <= prev {
			t.Fatalf("call %d: %q <= previous %q", n, next, prev)
		}
		prev = next
	}
}

func TestGenerator_NilClockUsesWallTime(t *testing.T) {
	t.Parallel()
	before := ulid.Timestamp(time.Now())
	id := ids.NewGenerator(nil).New()
	after := ulid.Timestamp(time.Now())

	ts := ulid.MustParseStrict(id).Time()
	if ts < before || ts > after {
		t.Fatalf("timestamp %d outside [%d, %d]", ts, before, after)
	}
}

// generateConcurrently runs workers goroutines that each call newID perID times and
// returns each worker's ids in call order.
func generateConcurrently(workers, perID int, newID func() string) [][]string {
	out := make([][]string, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			<-start
			seq := make([]string, 0, perID)
			for i := 0; i < perID; i++ {
				seq = append(seq, newID())
			}
			out[w] = seq
		}(w)
	}
	close(start)
	wg.Wait()
	return out
}

func assertUniqueAndOrdered(t *testing.T, perWorker [][]string, want int) {
	t.Helper()
	seen := make(map[string]struct{}, want)
	for w, seq := range perWorker {
		for i, id := range seq {
			if !ids.IsValid(id) {
				t.Fatalf("worker %d id %d: IsValid(%q) = false", w, i, id)
			}
			if i > 0 && id <= seq[i-1] {
				t.Fatalf("worker %d id %d: %q <= previous %q", w, i, id, seq[i-1])
			}
			if _, dup := seen[id]; dup {
				t.Fatalf("duplicate id %q", id)
			}
			seen[id] = struct{}{}
		}
	}
	if len(seen) != want {
		t.Fatalf("got %d unique ids, want %d", len(seen), want)
	}
}

func TestGenerator_Concurrent_UniqueAndOrdered(t *testing.T) {
	t.Parallel()
	const workers, perWorker = 8, 1250 // 10,000 ids

	tests := []struct {
		name  string
		clock func() time.Time
	}{
		{name: "wall clock", clock: time.Now},
		{name: "frozen clock", clock: fixedClock(time.Date(2026, 3, 3, 3, 3, 3, 0, time.UTC))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := ids.NewGenerator(tc.clock)
			got := generateConcurrently(workers, perWorker, g.New)
			assertUniqueAndOrdered(t, got, workers*perWorker)
		})
	}
}

func TestNew_DefaultGenerator_ConcurrentUnique(t *testing.T) {
	t.Parallel()
	got := generateConcurrently(8, 1250, ids.New)
	assertUniqueAndOrdered(t, got, 10_000)
}

func TestIsValid(t *testing.T) {
	t.Parallel()
	valid := ids.NewGenerator(nil).New()

	tests := []struct {
		name string
		in   string
		want bool
	}{
		{name: "generated id", in: valid, want: true},
		{name: "all zeros", in: "00000000000000000000000000", want: true},
		{name: "max ULID", in: "7ZZZZZZZZZZZZZZZZZZZZZZZZZ", want: true},
		{name: "spec example", in: "01ARZ3NDEKTSV4RRFFQ69G5FAV", want: true},
		{name: "empty", in: "", want: false},
		{name: "too short", in: "01ARZ3NDEKTSV4RRFFQ69G5FA", want: false},
		{name: "too long", in: "01ARZ3NDEKTSV4RRFFQ69G5FAVX", want: false},
		{name: "lowercase", in: "01arz3ndektsv4rrffq69g5fav", want: false},
		{name: "one lowercase char", in: "01ARZ3NDEKTSV4RRFFQ69G5FAv", want: false},
		{name: "letter I", in: "01ARZ3NDEKTSV4RRFFQ69G5FAI", want: false},
		{name: "letter L", in: "01ARZ3NDEKTSV4RRFFQ69G5FAL", want: false},
		{name: "letter O", in: "01ARZ3NDEKTSV4RRFFQ69G5FAO", want: false},
		{name: "letter U", in: "01ARZ3NDEKTSV4RRFFQ69G5FAU", want: false},
		{name: "hyphen", in: "01ARZ3NDEK-SV4RRFFQ69G5FAV", want: false},
		{name: "space", in: "01ARZ3NDEKTSV4RRFFQ69G5FA ", want: false},
		{name: "overflows 128 bits", in: "8ZZZZZZZZZZZZZZZZZZZZZZZZZ", want: false},
		{name: "multibyte rune", in: "01ARZ3NDEKTSV4RRFFQ69G5FÁ", want: false},
		{name: "UUID", in: "123e4567-e89b-12d3-a456-426614174000", want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := ids.IsValid(tc.in); got != tc.want {
				t.Fatalf("IsValid(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestNew_ReturnsValidUppercase(t *testing.T) {
	t.Parallel()
	id := ids.New()
	if !ids.IsValid(id) || strings.ToUpper(id) != id {
		t.Fatalf("New() = %q, want a valid uppercase ULID", id)
	}
}

func TestUUID_FormatsTheULIDBytes(t *testing.T) {
	got, err := ids.UUID("01HZX4K9B6Q8V7N2M3P5R7T9W1")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`).MatchString(got) {
		t.Fatalf("UUID = %q", got)
	}
	id := ulid.MustParseStrict("01HZX4K9B6Q8V7N2M3P5R7T9W1")
	if strings.ReplaceAll(got, "-", "") != hex.EncodeToString(id[:]) {
		t.Fatalf("UUID %q is not the ULID's bytes %x", got, id[:])
	}
	if got, _ := ids.UUID("00000000000000000000000000"); got != "00000000-0000-0000-0000-000000000000" {
		t.Errorf("zero ULID = %q", got)
	}
	if got, _ := ids.UUID("7ZZZZZZZZZZZZZZZZZZZZZZZZZ"); got != "ffffffff-ffff-ffff-ffff-ffffffffffff" {
		t.Errorf("max ULID = %q", got)
	}
	for _, bad := range []string{"", "01hzx4k9b6q8v7n2m3p5r7t9w1", "81HZX4K9B6Q8V7N2M3P5R7T9W1", "01HZX4K9B6Q8V7N2M3P5R7T9W", "not-a-ulid"} {
		if _, err := ids.UUID(bad); !errors.Is(err, ids.ErrInvalidID) {
			t.Errorf("ids.UUID(%q) err = %v", bad, err)
		}
	}
}
