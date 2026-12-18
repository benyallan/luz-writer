package ids

import (
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"
)

// Generator produces ULIDs: 26-character, uppercase Crockford base32 strings whose
// lexicographic order follows their creation order.
type Generator interface {
	New() string
}

// crockford is the uppercase Crockford base32 alphabet used by the ULID text encoding.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// generator is the default Generator. Monotonic entropy (ADR-0001) increments the random
// part when several ids share a millisecond; the mutex makes it safe for concurrent use.
type generator struct {
	mu      sync.Mutex
	clock   func() time.Time
	entropy *ulid.MonotonicEntropy
	lastMS  uint64
}

// NewGenerator returns a monotonic, goroutine-safe Generator that reads the time from
// clock. A nil clock means time.Now.
//
// Ids from one Generator are strictly increasing, even when several ids share a
// millisecond or the clock moves backwards: the timestamp never goes below the last one
// issued.
func NewGenerator(clock func() time.Time) Generator {
	if clock == nil {
		clock = time.Now
	}
	return &generator{
		clock:   clock,
		entropy: ulid.Monotonic(rand.Reader, 0),
	}
}

// New returns the next id.
func (g *generator) New() string {
	g.mu.Lock()
	defer g.mu.Unlock()

	ms := ulid.Timestamp(g.clock())
	if ms < g.lastMS {
		ms = g.lastMS
	}
	for {
		id, err := ulid.New(ms, g.entropy)
		if err == nil {
			g.lastMS = ms
			return id.String()
		}
		if !errors.Is(err, ulid.ErrMonotonicOverflow) {
			// Only reachable if crypto/rand fails or the clock is past year 10889;
			// neither can be handled by a caller of a string-returning API.
			panic("ids: cannot generate ULID: " + err.Error())
		}
		// The random part is exhausted for this millisecond: move to the next one.
		ms++
	}
}

var defaultGenerator = NewGenerator(time.Now)

// New returns an id from the package's default Generator, which uses time.Now.
// Prefer an injected Generator where tests need a controlled clock.
func New() string {
	return defaultGenerator.New()
}

// IsValid reports whether s is a canonical ULID: 26 characters of uppercase Crockford
// base32 whose first character is at most '7' (larger values overflow 128 bits).
func IsValid(s string) bool {
	if len(s) != ulid.EncodedSize {
		return false
	}
	if s[0] > '7' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !isCrockford(s[i]) {
			return false
		}
	}
	return true
}

func isCrockford(c byte) bool {
	for i := 0; i < len(crockford); i++ {
		if crockford[i] == c {
			return true
		}
	}
	return false
}

// ErrInvalidID is returned for a string that is not a canonical ULID.
var ErrInvalidID = errors.New("ids: not a canonical ULID")

// UUID formats the 128 bits of the ULID s as a lowercase RFC 9562 UUID string
// (8-4-4-4-12 hex digits). The result is stable for s but carries no UUID version or variant
// bits: it is a UUID-shaped rendering of the same 16 bytes, for formats that require UUID
// syntax (EPUB's urn:uuid identifier). s must satisfy IsValid.
func UUID(s string) (string, error) {
	if !IsValid(s) {
		return "", ErrInvalidID
	}
	id, err := ulid.ParseStrict(s)
	if err != nil {
		return "", ErrInvalidID
	}
	const hexd = "0123456789abcdef"
	out := make([]byte, 0, 36)
	for i, b := range id {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			out = append(out, '-')
		}
		out = append(out, hexd[b>>4], hexd[b&0xf])
	}
	return string(out), nil
}
