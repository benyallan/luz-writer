package solver

import "testing"

func TestValidOptionID(t *testing.T) {
	t.Parallel()
	for id, want := range map[string]bool{
		"core.document_class": true, "com.example.cover-studio.a5": true, "a.b": true,
		"": false, "core": false, "core.": false, ".x": false, "a..b": false, "core.a b": false, "co re.a": false, "core.é": false,
	} {
		if got := ValidOptionID(id); got != want {
			t.Errorf("ValidOptionID(%q) = %v, want %v", id, got, want)
		}
	}
	for _, o := range append(CoreOptionsA(), CoreOptionsB()...) {
		if !ValidOptionID(o.ID) {
			t.Errorf("ValidOptionID(%q) = false for a Core option", o.ID)
		}
	}
}
