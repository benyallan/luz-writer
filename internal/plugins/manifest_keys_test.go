package plugins

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// No map of the manifest holds structs today; the fields below one would be compared too.
func TestCheckKeys_StructInMap(t *testing.T) {
	t.Parallel()
	dec := json.NewDecoder(strings.NewReader(`{"A": {"ID": "x"}}`))
	err := checkKeys(dec, reflect.TypeFor[map[string]PanelContribution](), nil)
	if err == nil || err.Error() != `A.ID: key must be written "id"` {
		t.Fatalf("err = %v", err)
	}
}
