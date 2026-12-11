package fsutil

import (
	"errors"
	"runtime"
	"testing"
)

// assetPathCases is the accept/reject table of CheckAssetPath. The exporter (LinkAssets) and
// preflight PF-AST-004 both call CheckAssetPath, so this table is the contract both inherit.
var assetPathCases = []struct {
	rel string
	ok  bool
}{
	// Accepted: clean, slash-separated, below assets/.
	{"assets/a.png", true},
	{"assets/fig/a.png", true},
	{"assets/deep/er/a b.png", true},
	{"assets/.hidden.png", true},
	{"assets/a..b.png", true},
	{"assets/...", true},
	{"assets/ä ç.png", true},

	// Refused: not below assets/.
	{"", false},
	{"assets", false},
	{"a.png", false},
	{"figs/a.png", false},
	{"assetsx/a.png", false},
	{"Assets/a.png", false},
	{"./assets/a.png", false},
	{"/assets/a.png", false},
	{"/etc/passwd", false},
	{"../assets/a.png", false},

	// Refused: below assets/ but not in clean form.
	{"assets/", false},
	{"assets//a.png", false},
	{"assets/./a.png", false},
	{"assets/.", false},
	{"assets/..", false},
	{"assets/../a.png", false},
	{"assets/fig/../a.png", false},
	{"assets/a.png/", false},
	{"assets/a.png/.", false},
	{`assets\a.png`, false},
	{`assets/fig\a.png`, false},
	{"assets/a\x00.png", false},
	{"assets/C:/a.png", runtime.GOOS != "windows"},
}

func TestCheckAssetPath(t *testing.T) {
	for _, c := range assetPathCases {
		err := CheckAssetPath(c.rel)
		if (err == nil) != c.ok {
			t.Errorf("CheckAssetPath(%q) = %v, want ok=%v", c.rel, err, c.ok)
		}
		if err != nil && !errors.Is(err, ErrPathTraversal) {
			t.Errorf("CheckAssetPath(%q) = %v, want it to wrap ErrPathTraversal", c.rel, err)
		}
	}
}

func TestCheckAssetPath_WindowsReservedNames(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("filepath.IsLocal refuses reserved device names only on Windows")
	}
	for _, rel := range []string{"assets/NUL", "assets/com1.png", "assets/fig/CON"} {
		if err := CheckAssetPath(rel); !errors.Is(err, ErrPathTraversal) {
			t.Errorf("CheckAssetPath(%q) = %v, want ErrPathTraversal", rel, err)
		}
	}
}

func TestCheckSegment(t *testing.T) {
	cases := []struct {
		s  string
		ok bool
	}{
		{"a", true},
		{"a.png", true},
		{".a", true},
		{"...", true},
		{"lualatex", true},
		{"", false},
		{".", false},
		{"..", false},
		{"a/b", false},
		{"/a", false},
		{`a\b`, false},
		{"a\x00", false},
	}
	for _, c := range cases {
		err := CheckSegment(c.s)
		if (err == nil) != c.ok {
			t.Errorf("CheckSegment(%q) = %v, want ok=%v", c.s, err, c.ok)
		}
		if err != nil && !errors.Is(err, ErrPathTraversal) {
			t.Errorf("CheckSegment(%q) = %v, want it to wrap ErrPathTraversal", c.s, err)
		}
	}
}
