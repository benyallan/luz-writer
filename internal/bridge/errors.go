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
		ErrPermissionDenied, ErrValidationFailed, ErrInternal:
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
//     code and a sanitised message (no absolute paths, first line only);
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
	return &BridgeError{Code: code, Message: sanitizeMessage(err.Error())}
}

var projectRoot struct {
	mu   sync.RWMutex
	path string
}

// SetProjectRoot sets the open project's root directory so it is redacted from error
// messages. An empty string clears it. Safe for concurrent use.
func SetProjectRoot(root string) {
	projectRoot.mu.Lock()
	defer projectRoot.mu.Unlock()
	projectRoot.path = root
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
// "\\host\share") that start a word, so relative paths and ratios like "1/2" are kept.
var absPathPattern = regexp.MustCompile(`(^|[\s"'(\[=:,;])((?:/|[A-Za-z]:[\\/]|\\\\)[^\s"'()\[\],;:]+)`)

// stackLinePattern matches lines of a Go stack trace / goroutine dump: "goroutine N [...]",
// indented frame locations, "file.go:NN" references and "pkg.Func(...)" frames.
var stackLinePattern = regexp.MustCompile(`^(goroutine \d+|\s|panic:|.*\.go:\d+|[\w./*()-]+\(.*\)$)`)

// sanitizeMessage makes an error message safe to cross the bridge: it drops stack-trace
// lines, joins the remaining lines (e.g. errors.Join) with "; ", replaces the project root
// with "<project>", the home directory with "~" and any other absolute path with "<path>".
func sanitizeMessage(msg string) string {
	var kept []string
	for _, line := range strings.Split(strings.ReplaceAll(msg, "\r\n", "\n"), "\n") {
		if line == "" || stackLinePattern.MatchString(line) {
			continue
		}
		kept = append(kept, line)
	}
	msg = strings.Join(kept, "; ")
	msg = redactRoot(msg, currentProjectRoot(), projectPlaceholder)
	if home, err := os.UserHomeDir(); err == nil {
		msg = redactRoot(msg, home, homePlaceholder)
	}
	return absPathPattern.ReplaceAllString(msg, "${1}"+pathPlaceholder)
}

// redactRoot replaces every occurrence of root that ends at a path boundary with repl.
// Roots that are empty or a filesystem root are ignored.
func redactRoot(msg, root, repl string) string {
	if root == "" {
		return msg
	}
	root = filepath.Clean(root)
	if root == "." || root == filepath.VolumeName(root)+string(filepath.Separator) || root == "/" {
		return msg
	}
	re := regexp.MustCompile(regexp.QuoteMeta(root) + `([/\\]|[^\w.\-]|$)`)
	return re.ReplaceAllString(msg, strings.ReplaceAll(repl, "$", "$$")+"${1}")
}
