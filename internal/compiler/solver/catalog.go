package solver

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"sync"
)

// ErrDuplicateOption is returned when an option ID is already registered or
// appears twice in the same Register call.
var ErrDuplicateOption = errors.New("duplicate preamble option")

// Catalog is the registry of preamble options from the Core and plugins. It is
// safe for concurrent use. Options are copied on the way in and out, so
// callers cannot change registered options.
type Catalog struct {
	mu   sync.RWMutex
	opts map[string]PreambleOption
}

// NewCatalog returns an empty catalog.
func NewCatalog() *Catalog {
	return &Catalog{opts: make(map[string]PreambleOption)}
}

// Register validates and adds opts. It is atomic: if any option is invalid
// (ErrInvalidOption) or its ID is already registered or repeated in opts
// (ErrDuplicateOption), nothing is registered.
func (c *Catalog) Register(opts ...PreambleOption) error {
	batch := make(map[string]struct{}, len(opts))
	for _, o := range opts {
		if err := ValidateOption(o); err != nil {
			return err
		}
		if _, dup := batch[o.ID]; dup {
			return fmt.Errorf("solver: %w: %q repeated in batch", ErrDuplicateOption, o.ID)
		}
		batch[o.ID] = struct{}{}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	for _, o := range opts {
		if _, dup := c.opts[o.ID]; dup {
			return fmt.Errorf("solver: %w: %q already registered", ErrDuplicateOption, o.ID)
		}
	}
	for _, o := range opts {
		c.opts[o.ID] = o.clone()
	}
	return nil
}

// Get returns a copy of the option with the given ID.
func (c *Catalog) Get(id string) (PreambleOption, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	o, ok := c.opts[id]
	if !ok {
		return PreambleOption{}, false
	}
	return o.clone(), true
}

// All returns copies of every option sorted by Weight ascending, then ID
// ascending. The order does not depend on registration order.
func (c *Catalog) All() []PreambleOption {
	c.mu.RLock()
	out := make([]PreambleOption, 0, len(c.opts))
	for _, o := range c.opts {
		out = append(out, o.clone())
	}
	c.mu.RUnlock()

	slices.SortFunc(out, func(a, b PreambleOption) int {
		return cmp.Or(cmp.Compare(a.Weight, b.Weight), cmp.Compare(a.ID, b.ID))
	})
	return out
}
