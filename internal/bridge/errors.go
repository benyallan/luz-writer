package bridge

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"github.com/benyallan/luz-writer/internal/compiler/ast"
	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	wsvc "github.com/benyallan/luz-writer/internal/workspace"
)

// ErrorCode is the closed set of error codes a bridge method can return to the frontend
// (specs/06 §2, decisions G-07).
type ErrorCode string

// The 11 bridge error codes. The set is closed: any error that is not mapped to one of the
// first ten codes is reported as ErrInternal.
const (
	ErrProjectNotOpen    ErrorCode = "ERR_PROJECT_NOT_OPEN"
	ErrLastNodeProtected ErrorCode = "ERR_LAST_NODE_PROTECTED"
	ErrPathTraversal     ErrorCode = "ERR_PATH_TRAVERSAL"
	ErrCyclicDependency  ErrorCode = "ERR_CYCLIC_DEPENDENCY"
	ErrPreFlightFailed   ErrorCode = "ERR_PREFLIGHT_FAILED"
	ErrEngineNotFound    ErrorCode = "ERR_ENGINE_NOT_FOUND"
	ErrPluginSignature   ErrorCode = "ERR_PLUGIN_SIGNATURE"
	ErrLicenseRequired   ErrorCode = "ERR_LICENSE_REQUIRED"
	ErrPermissionDenied  ErrorCode = "ERR_PERMISSION_DENIED"
	ErrValidationFailed  ErrorCode = "ERR_VALIDATION_FAILED"
	ErrRevisionConflict  ErrorCode = "ERR_REVISION_CONFLICT"
	ErrInternal          ErrorCode = "ERR_INTERNAL"
)

// internalMessage is the generic message sent to the frontend for ErrInternal. The original
// cause is logged Go-side only.
const internalMessage = "an unexpected internal error occurred"

// BridgeError is the only error type returned by bridge methods. Wails serialises it to JSON.
type BridgeError struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	Details any       `json:"details,omitempty"`
}

// Error returns "CODE: message".
func (e *BridgeError) Error() string { return string(e.Code) + ": " + e.Message }

// validCode reports whether code belongs to the closed ErrorCode set.
func validCode(code ErrorCode) bool {
	switch code {
	case ErrProjectNotOpen, ErrLastNodeProtected, ErrPathTraversal, ErrCyclicDependency,
		ErrPreFlightFailed, ErrEngineNotFound, ErrPluginSignature, ErrLicenseRequired,
		ErrPermissionDenied, ErrValidationFailed, ErrRevisionConflict, ErrInternal:
		return true
	}
	return false
}

type registration struct {
	sentinel error
	code     ErrorCode
}

// registry holds sentinel->code mappings in registration order. It is the bridge wiring
// table, filled by bridge constructors (no init-time side effects in domain packages).
var registry struct {
	mu      sync.RWMutex
	entries []registration
}

// Register maps a domain sentinel error to a bridge error code. It is safe for concurrent
// use. Registering the same sentinel again replaces its code. A nil sentinel or a code
// outside the closed set is ignored (such errors map to ERR_INTERNAL).
func Register(sentinel error, code ErrorCode) {
	if sentinel == nil || !validCode(code) {
		return
	}
	registry.mu.Lock()
	defer registry.mu.Unlock()
	for i, r := range registry.entries {
		if sameError(r.sentinel, sentinel) {
			registry.entries[i].code = code
			return
		}
	}
	registry.entries = append(registry.entries, registration{sentinel: sentinel, code: code})
}

var registerSharedErrorsOnce sync.Once

// registerSharedErrors maps the sentinels that several bridges return: no project open, a path
// that leaves the project, and an AST validation failure. It is the one registration point for
// them; every bridge constructor calls it, and it runs once per process.
func registerSharedErrors() {
	registerSharedErrorsOnce.Do(func() {
		Register(wsvc.ErrProjectNotOpen, ErrProjectNotOpen)
		Register(fsutil.ErrPathTraversal, ErrPathTraversal)
		Register(ast.ErrValidationFailed, ErrValidationFailed)
	})
}

// sameError compares two errors with == only when their dynamic type is comparable, so a
// non-comparable error value never panics.
func sameError(a, b error) bool {
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return a == b
}

// lookup returns the code of the first registered sentinel that err matches via errors.Is.
func lookup(err error) (ErrorCode, bool) {
	registry.mu.RLock()
	defer registry.mu.RUnlock()
	for _, r := range registry.entries {
		if errors.Is(err, r.sentinel) {
			return r.code, true
		}
	}
	return "", false
}

// MapError converts any error into a *BridgeError:
//   - nil => nil;
//   - a *BridgeError (also when wrapped with %w) is returned unchanged;
//   - an error matching a registered sentinel (errors.Is, through %w wrapping) gets that
//     code and a sanitised message: Go stack frames are dropped, the other lines are joined
//     with "; ", and absolute paths are redacted (see sanitizeMessage). When nothing is left,
//     the message is the code's generic one, so it is never empty;
//   - anything else => ERR_INTERNAL with a generic message; the cause is logged Go-side only.
func MapError(err error) error {
	if err == nil {
		return nil
	}
	var be *BridgeError
	if errors.As(err, &be) && be != nil {
		return be
	}
	code, ok := lookup(err)
	if !ok || code == ErrInternal {
		slog.Error("bridge: internal error", "error", err)
		return &BridgeError{Code: ErrInternal, Message: internalMessage}
	}
	msg := sanitizeMessage(err.Error())
	if strings.TrimSpace(msg) == "" {
		msg = genericMessage(code)
	}
	return &BridgeError{Code: code, Message: msg}
}

// genericMessage is the message of code when an error has no text that can cross the bridge.
func genericMessage(code ErrorCode) string {
	switch code {
	case ErrProjectNotOpen:
		return "no project is open"
	case ErrLastNodeProtected:
		return "the last node cannot be removed"
	case ErrPathTraversal:
		return "the path is outside the project"
	case ErrCyclicDependency:
		return "the operation would create a cycle"
	case ErrPreFlightFailed:
		return "the pre-flight check failed"
	case ErrEngineNotFound:
		return "the TeX engine was not found"
	case ErrPluginSignature:
		return "the plugin signature is not valid"
	case ErrLicenseRequired:
		return "a license is required"
	case ErrPermissionDenied:
		return "permission denied"
	case ErrValidationFailed:
		return "the data is not valid"
	case ErrRevisionConflict:
		return "the document was changed in another window"
	}
	return internalMessage
}

// projectRoot is the open project's root and its redaction pattern, compiled once by
// SetProjectRoot.
var projectRoot struct {
	mu   sync.RWMutex
	path string
	re   *regexp.Regexp
}

// SetProjectRoot sets the open project's root directory so it is redacted from error
// messages. An empty string clears it. Safe for concurrent use.
func SetProjectRoot(root string) {
	projectRoot.mu.Lock()
	defer projectRoot.mu.Unlock()
	projectRoot.path = root
	projectRoot.re = compileRoot(root)
}

func currentProjectRoot() string {
	projectRoot.mu.RLock()
	defer projectRoot.mu.RUnlock()
	return projectRoot.path
}

const (
	projectPlaceholder = "<project>"
	homePlaceholder    = "~"
	pathPlaceholder    = "<path>"
)

// absPathPattern matches absolute path tokens (Unix "/a/b", Windows "C:\a" or "C:/a", UNC
// "\\host\share") that start a word, so relative paths and ratios like "1/2" are kept. A token
// ends at the first space or punctuation; it redacts compiler log lines, where text follows a
// path with no separator. Messages use redactAbsPaths instead.
var absPathPattern = regexp.MustCompile(`(^|[\s"'(\[=:,;])((?:/|[A-Za-z]:[\\/]|\\\\)[^\s"'()\[\],;:]+)`)

// absPathStart matches the start of an absolute path: what precedes it (group 1) and its first
// characters (group 2).
var absPathStart = regexp.MustCompile("(^|[\\s\"'`(\\[=:,;])((?:/|[A-Za-z]:[\\\\/]|\\\\\\\\)[^\\s\"')\\],;:])")

// barePathEnd matches what ends an unquoted path: the ": " of Go error wrapping, a ":12" line
// number, or the "; " between joined messages.
var barePathEnd = regexp.MustCompile(`:\s|:\d+(?:[:\s]|$)|;\s`)

// redactAbsPaths replaces every absolute path in msg with "<path>", including paths with
// spaces, parentheses or commas. A path after a quote or bracket ends at the matching closing
// one. A bare path ends at barePathEnd or at the end of msg: plain words after it cannot be told
// from a file name with spaces, so they are redacted too rather than risk leaking a fragment.
//
// Its cost is linear in len(msg): bracket pairs are found once, and a quote kind with no closing
// mark left is not searched for again.
func redactAbsPaths(msg string) string {
	var b strings.Builder
	var brackets map[int]int
	unclosed := map[byte]bool{}
	for pos := 0; ; {
		m := absPathStart.FindStringSubmatchIndex(msg[pos:])
		if m == nil {
			b.WriteString(msg[pos:])
			return b.String()
		}
		// Search past the matched prefix, so the colon of "C:" never ends the path.
		start, from := pos+m[4], pos+m[5]
		b.WriteString(msg[pos:start])
		b.WriteString(pathPlaceholder)
		end := -1
		if start > 0 {
			switch opener := msg[start-1]; opener {
			case '"', '\'', '`':
				if !unclosed[opener] {
					end = quoteEnd(msg, from, opener)
					unclosed[opener] = end < 0
				}
			case '(', '[':
				if brackets == nil {
					brackets = bracketPairs(msg)
				}
				if e, ok := brackets[start-1]; ok {
					end = e
				}
			}
		}
		if end < from {
			end = len(msg)
			if loc := barePathEnd.FindStringIndex(msg[from:]); loc != nil {
				end = from + loc[0]
			}
		}
		pos = end
	}
}

// quoteEnd returns the index at or after from of the quote that closes a quoted path in s, or
// -1. A quote inside a word ("Bob's") or escaped by %q (an odd run of backslashes before a
// double quote) does not close it.
func quoteEnd(s string, from int, quote byte) int {
	for i := from; i < len(s); i++ {
		if s[i] != quote || (i+1 < len(s) && isWordByte(s[i+1])) {
			continue
		}
		slashes := 0
		for quote == '"' && i-slashes > from && s[i-slashes-1] == '\\' {
			slashes++
		}
		if slashes%2 == 0 {
			return i
		}
	}
	return -1
}

// bracketPairs maps the index of every closed "(" and "[" in s to the index that closes it. The
// two kinds are matched independently.
func bracketPairs(s string) map[int]int {
	pairs := map[int]int{}
	var round, square []int
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			round = append(round, i)
		case '[':
			square = append(square, i)
		case ')':
			if n := len(round); n > 0 {
				pairs[round[n-1]], round = i, round[:n-1]
			}
		case ']':
			if n := len(square); n > 0 {
				pairs[square[n-1]], square = i, square[:n-1]
			}
		}
	}
	return pairs
}

// isWordByte reports whether c is part of a word; every non-ASCII byte is.
func isWordByte(c byte) bool {
	return c >= 0x80 || c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// Go stack trace lines. A goroutine header and a tab-indented location ("file.go:N", an assembly
// or C file, or "<autogenerated>:N") are always part of a trace; a "pkg.Func(...)", "panic(...)"
// or "created by ..." line only when a location follows it.
var (
	goroutineLine = regexp.MustCompile(`^goroutine \d+ (?:\w+=\S+ )*\[`)
	frameLocation = regexp.MustCompile(`^\t(?:(?:(?:/|[A-Za-z]:[\\/]).*|\S+)\.(?:go|s|c|h)|<autogenerated>):\d+`)
	frameFunction = regexp.MustCompile(`^(?:created by .+|[^\s(]+\(.*\))$`)
)

// dropStackLines returns the lines of msg that are neither blank nor part of a Go stack trace.
func dropStackLines(msg string) []string {
	lines := strings.Split(strings.ReplaceAll(msg, "\r\n", "\n"), "\n")
	var kept []string
	for i, line := range lines {
		switch {
		case strings.TrimSpace(line) == "", goroutineLine.MatchString(line), frameLocation.MatchString(line):
		case frameFunction.MatchString(line) && i+1 < len(lines) && frameLocation.MatchString(lines[i+1]):
		default:
			kept = append(kept, line)
		}
	}
	return kept
}

// sanitizeMessage makes an error message safe to cross the bridge: it drops Go stack trace
// lines, joins the remaining lines (e.g. errors.Join) with "; ", replaces the project root
// with "<project>", the home directory with "~" and any other absolute path with "<path>".
// The result is empty when msg holds nothing else than a stack trace.
func sanitizeMessage(msg string) string {
	msg = strings.Join(dropStackLines(msg), "; ")
	msg = redactRoot(msg, currentProjectRoot(), projectPlaceholder)
	if home, err := os.UserHomeDir(); err == nil {
		msg = redactRoot(msg, home, homePlaceholder)
	}
	return redactAbsPaths(msg)
}

// redactRoot replaces every occurrence of root that ends at a path boundary with repl.
// Roots that are empty or a filesystem root are ignored.
func redactRoot(msg, root, repl string) string {
	re := rootPattern(root)
	if re == nil {
		return msg
	}
	return re.ReplaceAllString(msg, strings.ReplaceAll(repl, "$", "$$")+"${1}")
}

// rootPattern returns the pattern of root: the one SetProjectRoot compiled when root is the
// project root, a new one otherwise.
func rootPattern(root string) *regexp.Regexp {
	projectRoot.mu.RLock()
	path, re := projectRoot.path, projectRoot.re
	projectRoot.mu.RUnlock()
	if root == path {
		return re
	}
	return compileRoot(root)
}

// compileRoot compiles the redaction pattern of root, or returns nil for a root that is empty
// or a filesystem root.
func compileRoot(root string) *regexp.Regexp {
	if root == "" {
		return nil
	}
	root = filepath.Clean(root)
	if root == "." || root == filepath.VolumeName(root)+string(filepath.Separator) || root == "/" {
		return nil
	}
	return regexp.MustCompile(regexp.QuoteMeta(root) + `([/\\]|[^\w.\-]|$)`)
}
