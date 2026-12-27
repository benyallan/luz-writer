package fsutil

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// ErrPathTraversal is returned by SafeJoin when a user-controlled path would resolve outside
// its root. The bridge maps it to ERR_PATH_TRAVERSAL.
var ErrPathTraversal = errors.New("path traversal")

// NameError is the cause, inside an error that wraps ErrPathTraversal, of a path refused only for
// a name that Win32 would map to another file, such as "com1.png" or "a:b": the path does not
// leave its root, so callers can name the real problem (LW-293).
type NameError struct {
	Reason string // continues a sentence about the path, e.g. `has a ":" in a segment`
}

func (e *NameError) Error() string { return e.Reason }

// Unwrap returns ErrPathTraversal: a refused name is refused like any other unsafe path.
func (e *NameError) Unwrap() error { return ErrPathTraversal }

// ErrTooManySymlinks is wrapped by SafeJoin's error when resolving the path meets a symlink
// loop (or more than maxSymlinkHops links). Like ENOTDIR (a path part that is a file), it is a
// problem of the path itself, which callers can report as such (LW-229).
var ErrTooManySymlinks = errors.New("too many levels of symbolic links")

// maxSymlinkHops bounds how many dangling symlinks SafeJoin follows by hand while resolving
// a path, so that a link cycle ends in an error instead of looping.
const maxSymlinkHops = 255

// SafeJoin joins the user-controlled relative path rel to root and returns the result when it
// stays inside root. It returns an error wrapping ErrPathTraversal when rel:
//
//   - is absolute, rooted or carries a volume name, in either Unix or Windows form
//     ("/etc/passwd", `\Windows`, `C:\x`, "C:x", `\\server\share`), on every OS;
//   - contains a ".." segment anywhere, with "/" or `\` as separator, even when it would
//     lexically stay inside root ("a/../b" is rejected as well);
//   - contains a NUL byte, a backslash (a separator on Windows but a name character on Unix,
//     so the same path would name different files), or is not local according to
//     filepath.IsLocal;
//   - has a segment that Win32 would map to another file (LW-124), on every OS: one ending
//     in "." or a space (other than "."), one containing ":" (a drive or an NTFS alternate
//     data stream), or one whose base name (before the first ".", trailing spaces ignored)
//     is a reserved device name in any case: CON, PRN, AUX, NUL, COM1-9, LPT1-9 (and the
//     superscript ¹²³ forms), CONIN$, CONOUT$;
//   - resolves, through symlinks in the part of the path that already exists (including
//     dangling links and the final component), to a location outside root.
//
// An empty rel and "." both name root itself: SafeJoin returns the cleaned absolute root.
// Other inputs are cleaned ("a//b/./c" becomes "a/b/c"). The target does not need to exist.
//
// The returned path is filepath.Join(absRoot, cleanRel), spelled under the root the caller
// gave (it is not rewritten to the symlink-resolved location). root must be non-empty; a
// relative root is made absolute against the working directory. Errors other than traversal
// (an empty root, a symlink cycle, a file used as a directory, permission errors) are
// returned as is and do not wrap ErrPathTraversal.
func SafeJoin(root, rel string) (string, error) {
	if root == "" {
		return "", errors.New("fsutil: SafeJoin: empty root")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("fsutil: SafeJoin: root %q: %w", root, err)
	}

	cleanRel, err := cleanRelative(rel)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(absRoot, cleanRel)

	resolvedRoot, err := resolve(absRoot, 0)
	if err != nil {
		return "", fmt.Errorf("fsutil: SafeJoin: resolve root %q: %w", root, err)
	}
	resolvedTarget, err := resolve(joined, 0)
	if err != nil {
		return "", fmt.Errorf("fsutil: SafeJoin: resolve %q: %w", rel, err)
	}
	if !within(resolvedRoot, resolvedTarget) {
		return "", fmt.Errorf("fsutil: SafeJoin: %q resolves outside root: %w", rel, ErrPathTraversal)
	}
	return joined, nil
}

// CheckRelPath applies the lexical checks of SafeJoin to rel, without a root and without touching
// the disk: nil means that SafeJoin can refuse rel only because of a symlink or an I/O error. Any
// other result wraps ErrPathTraversal.
func CheckRelPath(rel string) error {
	_, err := cleanRelative(rel)
	return err
}

// cleanRelative applies the lexical checks to rel and returns it cleaned with the OS
// separator. "" and "." both become ".".
func cleanRelative(rel string) (string, error) {
	if rel == "" || rel == "." {
		return ".", nil
	}
	traversal := func(reason string) error {
		return fmt.Errorf("fsutil: SafeJoin: %q %s: %w", rel, reason, ErrPathTraversal)
	}
	if strings.IndexByte(rel, 0) >= 0 {
		return "", traversal("contains a NUL byte")
	}
	// Portable checks: a project may be authored on one OS and opened on another, so the
	// Windows forms are refused on Unix too and the Unix forms on Windows.
	if rel[0] == '/' || rel[0] == '\\' {
		return "", traversal("is rooted")
	}
	if hasDriveLetter(rel) {
		return "", traversal("has a volume name")
	}
	if filepath.IsAbs(rel) || filepath.VolumeName(rel) != "" {
		return "", traversal("is absolute")
	}
	for _, seg := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", traversal(`contains a ".." segment`)
		}
	}
	if strings.IndexByte(rel, '\\') >= 0 {
		return "", traversal("contains a backslash")
	}
	for _, seg := range strings.Split(rel, "/") {
		if reason := windowsAlias(seg); reason != "" {
			return "", fmt.Errorf("fsutil: SafeJoin: %q %w: %w", rel, &NameError{Reason: reason}, ErrPathTraversal)
		}
	}
	cleaned := filepath.Clean(filepath.FromSlash(rel))
	if !filepath.IsLocal(cleaned) {
		return "", traversal("is not a local path")
	}
	return cleaned, nil
}

// windowsAlias returns why Win32 path normalisation would map the path segment seg to a
// different file, or "" when it would not. "" and "." segments are cleaned away and pass.
func windowsAlias(seg string) string {
	if seg == "" || seg == "." {
		return ""
	}
	if strings.IndexByte(seg, ':') >= 0 {
		return `has a ":" in a segment`
	}
	if last := seg[len(seg)-1]; last == '.' || last == ' ' {
		return "has a segment ending in a dot or a space"
	}
	base, _, _ := strings.Cut(seg, ".")
	base = strings.TrimRight(base, " ")
	if isReservedDeviceName(base) {
		return fmt.Sprintf("uses the reserved device name %q", base)
	}
	return ""
}

// isReservedDeviceName reports whether name is a Windows device name, in any case.
func isReservedDeviceName(name string) bool {
	switch strings.ToUpper(name) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
		// Windows also reserves the superscript digits ¹ ² ³ as port numbers.
		"COM¹", "COM²", "COM³", "LPT¹", "LPT²", "LPT³":
		return true
	}
	if len(name) == 4 {
		prefix := strings.ToUpper(name[:3])
		return (prefix == "COM" || prefix == "LPT") && '1' <= name[3] && name[3] <= '9'
	}
	return false
}

// hasDriveLetter reports whether s starts with a Windows drive specifier such as "C:".
func hasDriveLetter(s string) bool {
	if len(s) < 2 || s[1] != ':' {
		return false
	}
	c := s[0]
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}

// resolve returns the absolute, cleaned path p with every symlink in it resolved. The part of
// p that does not exist yet is kept as written and appended to the resolved existing prefix.
// A dangling symlink is followed by hand (hops counts how many so far), because
// filepath.EvalSymlinks fails on it but a later write would follow it.
func resolve(p string, hops int) (string, error) {
	if hops > maxSymlinkHops {
		return "", fmt.Errorf("fsutil: resolving %q: %w", p, ErrTooManySymlinks)
	}

	// Find the longest prefix of p that exists (Lstat, so a dangling link counts as existing).
	existing := filepath.Clean(p)
	var missing []string // components of p below existing, deepest first
	for {
		_, err := os.Lstat(existing)
		if err == nil {
			break
		}
		if isSymlinkLoop(err) {
			return "", fmt.Errorf("fsutil: resolving %q: %w: %w", existing, ErrTooManySymlinks, err)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break // reached the volume root; nothing of p exists
		}
		missing = append(missing, filepath.Base(existing))
		existing = parent
	}

	resolved, err := filepath.EvalSymlinks(existing)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			// EvalSymlinks reports a loop with an untyped error; the OS error has a type.
			if _, serr := os.Stat(existing); isSymlinkLoop(serr) {
				return "", fmt.Errorf("fsutil: resolving %q: %w", existing, ErrTooManySymlinks)
			}
			return "", err
		}
		// existing is present but EvalSymlinks hit a missing target: existing is a dangling
		// symlink (its parent exists and resolves, or Lstat of existing would have failed).
		resolved, err = followDangling(existing, hops)
		if err != nil {
			return "", err
		}
	}

	// A file used as a directory: Unix refuses it in the Lstat above, but Windows reports a
	// missing path.
	if len(missing) > 0 {
		if info, err := os.Stat(resolved); err == nil && !info.IsDir() {
			return "", &fs.PathError{Op: "resolve", Path: existing, Err: syscall.ENOTDIR}
		}
	}

	for i := len(missing) - 1; i >= 0; i-- {
		resolved = filepath.Join(resolved, missing[i])
	}
	return resolved, nil
}

// followDangling resolves the dangling symlink link by reading its target and resolving that.
func followDangling(link string, hops int) (string, error) {
	info, err := os.Lstat(link)
	if err != nil {
		return "", err
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		return "", fmt.Errorf("fsutil: cannot resolve %q: %w", link, fs.ErrNotExist)
	}
	target, err := os.Readlink(link)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(target) {
		parent, err := filepath.EvalSymlinks(filepath.Dir(link))
		if err != nil {
			return "", err
		}
		target = filepath.Join(parent, target)
	}
	return resolve(target, hops+1)
}

// within reports whether target is root or lies below it. Both must be absolute and clean.
func within(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil { // e.g. different volumes on Windows
		return false
	}
	if filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
