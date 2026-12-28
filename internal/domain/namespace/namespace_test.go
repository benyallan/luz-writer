package namespace

import "testing"

func TestValid(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		ns            string
		valid, plugin bool
	}{
		{"core", true, false},
		{"com.example", true, true},
		{"com.example.my-plugin", true, true},
		{"0.9", true, true},
		{"-.-", true, true},
		{"core.example", true, true},
		{"", false, false},
		{"bible", false, false}, // a single segment
		{"Core", false, false},
		{"core.", false, false},
		{".", false, false},
		{"..", false, false},
		{".com.example", false, false},
		{"com.example.", false, false},
		{"com..example", false, false},
		{"com.Example", false, false},
		{"com.exaMple", false, false}, // not only at the ends of a segment
		{"com.my_plugin", false, false},
		{"com.my plugin", false, false},
		{"com.exámple", false, false},
		{"com.example\n", false, false},
		{"com/example.x", false, false},
	} {
		if got := Valid(tc.ns); got != tc.valid {
			t.Errorf("Valid(%q) = %v, want %v", tc.ns, got, tc.valid)
		}
		if got := ValidPluginID(tc.ns); got != tc.plugin {
			t.Errorf("ValidPluginID(%q) = %v, want %v", tc.ns, got, tc.plugin)
		}
	}
}
