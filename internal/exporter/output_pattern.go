package exporter

import (
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// outputPattern tokens (references/04 §OUTPUT_PATTERN).
const (
	tokenProjectSlug = "projectSlug"
	tokenProfileSlug = "profileSlug"
	tokenNodeSlug    = "nodeSlug"
	tokenDate        = "date"

	// dateLayout is the {date} format: YYYY-MM-DD.
	dateLayout = "2006-01-02"
)

// tokenOrder fixes the order tokens are checked in, so errors are deterministic.
var tokenOrder = []string{tokenProjectSlug, tokenProfileSlug, tokenNodeSlug, tokenDate}

var (
	// ErrUnknownToken is returned when an outputPattern holds a {token} that is not one of
	// {projectSlug}, {profileSlug}, {nodeSlug} or {date}, or a "{" or "}" that does not
	// belong to a token.
	ErrUnknownToken = errors.New("exporter: unknown outputPattern token")

	// ErrMissingNodeSlugToken is returned when one output per node is produced
	// (split_per_node) but the outputPattern has no {nodeSlug}, so every unit would be
	// written to the same path.
	ErrMissingNodeSlugToken = errors.New("exporter: outputPattern needs {nodeSlug} for split_per_node")

	// ErrInvalidOutputPattern is returned when an outputPattern cannot name an output
	// file: it is empty, holds a backslash, ends in a directory, has an extension that does
	// not fit the target format, a token it uses has no value, or it resolves to the
	// project root itself.
	ErrInvalidOutputPattern = errors.New("exporter: invalid outputPattern")
)

// PatternVars holds the values substituted into an outputPattern.
//
// ProjectSlug is derived from the project title (G-03 interim, see ProjectSlug).
// NodeSlug is set only for a split_per_node unit; leave it empty for a merged export.
// Date is the injected clock reading; {date} is v.Date formatted as YYYY-MM-DD in
// v.Date's own location.
type PatternVars struct {
	ProjectSlug, ProfileSlug, NodeSlug string
	Date                               time.Time
}

// ProjectSlug returns the {projectSlug} value for a project title. The manifest has no
// slug field (gap G-03), so the interim rule is workspace.Slugify(title).
func ProjectSlug(title string) string {
	return workspace.Slugify(title)
}

// ResolveOutputPath substitutes the tokens of pattern with v and returns the resulting
// absolute path inside projectRoot.
//
// Errors:
//   - an unknown {token} or a stray "{" / "}" wraps ErrUnknownToken;
//   - v.NodeSlug is set but pattern has no {nodeSlug} wraps ErrMissingNodeSlugToken;
//   - an empty pattern, a used token with an empty value (or a zero v.Date for {date}),
//     a pattern that checkPatternShape refuses, or a result naming projectRoot itself
//     wraps ErrInvalidOutputPattern;
//   - a token value that is "." or ".." or holds a path separator or NUL, or a result
//     that escapes projectRoot (a "..", an absolute path, a symlink out), wraps
//     fsutil.ErrPathTraversal (ERR_PATH_TRAVERSAL). The final check is fsutil.SafeJoin.
func ResolveOutputPath(projectRoot, pattern string, v PatternVars) (string, error) {
	if pattern == "" {
		return "", fmt.Errorf("%w: pattern is empty", ErrInvalidOutputPattern)
	}
	tokens, err := patternTokens(pattern)
	if err != nil {
		return "", err
	}
	if v.NodeSlug != "" && !tokens[tokenNodeSlug] {
		return "", fmt.Errorf("%w: %q", ErrMissingNodeSlugToken, pattern)
	}

	values := map[string]string{
		tokenProjectSlug: v.ProjectSlug,
		tokenProfileSlug: v.ProfileSlug,
		tokenNodeSlug:    v.NodeSlug,
	}
	if !v.Date.IsZero() {
		values[tokenDate] = v.Date.Format(dateLayout)
	}
	pairs := make([]string, 0, 2*len(values))
	for _, name := range tokenOrder {
		if !tokens[name] {
			continue
		}
		value := values[name]
		if value == "" {
			return "", fmt.Errorf("%w: {%s} has no value", ErrInvalidOutputPattern, name)
		}
		if err := checkTokenValue(name, value); err != nil {
			return "", err
		}
		pairs = append(pairs, "{"+name+"}", value)
	}
	rel := strings.NewReplacer(pairs...).Replace(pattern)

	out, err := fsutil.SafeJoin(projectRoot, rel)
	if err != nil {
		return "", fmt.Errorf("exporter: outputPattern %q: %w", pattern, err)
	}
	// After SafeJoin, so that a pattern which also escapes the project keeps ERR_PATH_TRAVERSAL.
	if err := checkPatternShape(pattern); err != nil {
		return "", err
	}
	root, err := filepath.Abs(projectRoot)
	if err != nil {
		return "", fmt.Errorf("exporter: project root %q: %w", projectRoot, err)
	}
	if out == filepath.Clean(root) {
		return "", fmt.Errorf("%w: %q names the project root", ErrInvalidOutputPattern, pattern)
	}
	return out, nil
}

// checkPatternShape returns an error wrapping ErrInvalidOutputPattern when pattern cannot name a
// file on every OS: it holds a backslash (a separator on Windows, part of a file name elsewhere),
// or its last segment is empty, "." or "..", so that it names a directory.
func checkPatternShape(pattern string) error {
	if strings.Contains(pattern, `\`) {
		return fmt.Errorf(`%w: %q has a "\"; use "/" between folders`, ErrInvalidOutputPattern, pattern)
	}
	switch pattern[strings.LastIndex(pattern, "/")+1:] {
	case "", ".", "..":
		return fmt.Errorf("%w: %q ends in a folder, not in a file name", ErrInvalidOutputPattern, pattern)
	}
	return nil
}

// checkPatternExt returns an error wrapping ErrInvalidOutputPattern when the extension of pattern
// does not fit targetFormat: .pdf for pdf and .epub for epub, in any letter case. A tex-bundle is
// a .zip archive or a directory of any name (references/04 §PIPELINE tex-bundle), and an unknown
// format is reported by ValidateProfile, so neither is checked.
func checkPatternExt(pattern, targetFormat string) error {
	var want string
	switch targetFormat {
	case workspace.FormatPDF:
		want = ".pdf"
	case workspace.FormatEPUB:
		want = ".epub"
	default:
		return nil
	}
	if !strings.EqualFold(path.Ext(pattern), want) {
		return fmt.Errorf("%w: %q must end in %s for %s", ErrInvalidOutputPattern, pattern, want, targetFormat)
	}
	return nil
}

// patternTokens returns the set of token names used in pattern. Every "{...}" must be a
// known token and every brace must belong to one; otherwise it returns an error wrapping
// ErrUnknownToken.
func patternTokens(pattern string) (map[string]bool, error) {
	used := map[string]bool{}
	rest := pattern
	for {
		open := strings.IndexAny(rest, "{}")
		if open < 0 {
			return used, nil
		}
		if rest[open] == '}' {
			return nil, fmt.Errorf("%w: stray \"}\" in %q", ErrUnknownToken, pattern)
		}
		end := strings.IndexAny(rest[open+1:], "{}")
		if end < 0 || rest[open+1+end] != '}' {
			return nil, fmt.Errorf("%w: unclosed \"{\" in %q", ErrUnknownToken, pattern)
		}
		name := rest[open+1 : open+1+end]
		switch name {
		case tokenProjectSlug, tokenProfileSlug, tokenNodeSlug, tokenDate:
			used[name] = true
		default:
			return nil, fmt.Errorf("%w: {%s} in %q", ErrUnknownToken, name, pattern)
		}
		rest = rest[open+1+end+1:]
	}
}

// checkTokenValue rejects a token value that would change the directory structure of the
// pattern: it must stay a single path-segment fragment.
func checkTokenValue(name, value string) error {
	if value == "." || value == ".." || strings.ContainsAny(value, "/\\\x00") {
		return fmt.Errorf("exporter: {%s} value %q is not a single path segment: %w",
			name, value, fsutil.ErrPathTraversal)
	}
	return nil
}
