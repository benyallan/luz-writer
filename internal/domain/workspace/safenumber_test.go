package workspace_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

func TestFindUnsafeNumber(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		`{"a":9007199254740991,"b":-9007199254740991,"c":0.1,"d":[null,true,"9007199254740993"]}`: "",
		`9007199254740992`:                                      "|9007199254740992",
		`{"a":-9007199254740992}`:                               ".a|-9007199254740992",
		`{"b":1,"a":[0,{"x":1e20}]}`:                            ".a[1].x|1e20",
		`{"a":` + strings.Repeat("9", 40) + `}`:                 ".a|" + strings.Repeat("9", 40),
		`{"a":` + strings.Repeat("9", 5000) + `}`:               ".a|" + strings.Repeat("9", 40) + "...",
		`{"a":1e400}`:                                           ".a|1e400",
		`{"a":{"z":9007199254740993},"b":12345678901234567890}`: ".a.z|9007199254740993",
	} {
		dec := json.NewDecoder(strings.NewReader(in))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			t.Fatal(err)
		}
		got := ""
		if p, n, ok := workspace.FindUnsafeNumber(v); ok {
			got = p + "|" + n
		}
		if got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
	for _, v := range []any{float64(1 << 53), int64(1 << 53), -(1 << 53), uint64(1 << 53)} {
		if _, n, ok := workspace.FindUnsafeNumber(v); !ok || !strings.HasSuffix(n, "9007199254740992") {
			t.Errorf("%T %v: got %q, %v", v, v, n, ok)
		}
	}
	for _, v := range []any{float64(1<<53 - 1), int64(1<<53 - 1), -(1<<53 - 1), uint64(1<<53 - 1)} {
		if _, _, ok := workspace.FindUnsafeNumber(v); ok {
			t.Errorf("%T %v was refused", v, v)
		}
	}
}
