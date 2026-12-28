package plugins

import (
	"encoding/json"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

// No map of the manifest holds structs today; the fields below one would be compared too.
func TestCheckKeys_StructInMap(t *testing.T) {
	t.Parallel()
	err := checkKeys([]byte(`{"A": {"ID": "x"}}`), reflect.TypeFor[map[string]PanelContribution]())
	if err == nil || err.Error() != `A.ID: key must be written "id"` {
		t.Fatalf("err = %v", err)
	}
}

// Many values far down must not copy the path once each: a package of a few hundred bytes would
// keep ReadPackage busy for seconds, before its signature is checked. The walk starts with a
// path slice that is exactly full, the state in which an append copies it; one level deeper the
// values are containers, which append themselves.
func TestKeyChecker_ManyValuesBelowADeepPath(t *testing.T) {
	const depth, values = 8_000, 10_000
	for name, value := range map[string]string{"scalars": "0", "lists": "[]", "lists in lists": "[[]]", "objects": "{}", "keys": `{"a":0}`} {
		for spare := range 3 {
			list := "[" + strings.Repeat(value+",", values) + value + "]"
			c := keyChecker{dec: json.NewDecoder(strings.NewReader(list)), at: make([]pathStep, depth, depth+spare)}
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			if err := c.value(nil); err != nil {
				t.Fatal(err)
			}
			runtime.ReadMemStats(&after)
			if got := after.TotalAlloc - before.TotalAlloc; got > 20<<20 {
				t.Errorf("%s, %d spare: allocated %d MiB", name, spare, got>>20)
			}
			if len(c.at) != depth {
				t.Errorf("%s: path has %d steps after the walk, want %d", name, len(c.at), depth)
			}
		}
	}
}
