package fsutil

import (
	"fmt"
	"path/filepath"
	"strings"
)

// AssetsDir is the project directory that holds the files an export copies into its build
// workspace (exporter.BuildWorkspace.LinkAssets). A bookImage assetPath must lie below it.
const AssetsDir = "assets"

// CheckSegment rejects anything that is not a single, plain path segment: the empty string,
// "." and "..", anything holding a slash, a backslash or a NUL byte, anything Win32 would map to
// another file (see SafeJoin; "com1.png" or "a.", for example, on every OS, so that a project
// moves between systems), and anything filepath.IsLocal refuses. The error wraps
// ErrPathTraversal.
func CheckSegment(s string) error {
	notSegment := fmt.Errorf("%q is not a single path segment: %w", s, ErrPathTraversal)
	if s == "" || s == "." || s == ".." || strings.ContainsAny(s, "/\\\x00") {
		return notSegment
	}
	// Before IsLocal, which on Windows refuses some of these names without saying why.
	if reason := windowsAlias(s); reason != "" {
		return fmt.Errorf("%q %w: %w", s, &NameError{Reason: reason}, ErrPathTraversal)
	}
	if !filepath.IsLocal(s) {
		return notSegment
	}
	return nil
}

// CheckAssetPath checks that rel is a clean, slash-separated relative path below assets/:
// its first segment is exactly AssetsDir, it has at least one more segment, and every segment
// passes CheckSegment. So "assets/./a.png", "assets//a.png", "assets/a/../b.png",
// "assets/a.png/" and `assets\a.png` are all refused, even though some of them name a file
// inside assets/ once cleaned. The error wraps ErrPathTraversal.
//
// It is the single rule shared by the exporter (which copies exactly the paths it accepts)
// and preflight rule PF-AST-004 (which reports every path it refuses), so the two cannot
// disagree. It checks the form of rel only: containment on disk (symlinks) is SafeJoin's job.
func CheckAssetPath(rel string) error {
	if strings.IndexByte(rel, 0) >= 0 || strings.Contains(rel, `\`) {
		return fmt.Errorf("%q is not a slash-separated relative path: %w", rel, ErrPathTraversal)
	}
	segs := strings.Split(rel, "/")
	if len(segs) < 2 || segs[0] != AssetsDir {
		return fmt.Errorf("%q is not below %s/: %w", rel, AssetsDir, ErrPathTraversal)
	}
	for _, s := range segs {
		if err := CheckSegment(s); err != nil {
			return err
		}
	}
	return nil
}
