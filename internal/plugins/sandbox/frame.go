package sandbox

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// maxFrameBytes bounds one frame, and so the arguments and the result of a call.
const maxFrameBytes = 32 << 20

const (
	// maxValues bounds the values in the result of a call. A Go value takes much more memory than its
	// JSON: {} takes 2 bytes there, and over 100 as a map.
	maxValues = 200_000
	// maxArgs bounds the arguments of a method, for the same reason.
	maxArgs = 64
)

var (
	errFrameTooLarge = fmt.Errorf("sandbox: more than %d MiB in one message", maxFrameBytes>>20)
	// errTooDeep: encoding/json refuses more than 10000 levels.
	errTooDeep = errors.New("sandbox: a value is nested too deep")
	errTooMany = fmt.Errorf("sandbox: more than %d values in a result, or %d arguments of a method", maxValues, maxArgs)
)

// The kinds of frames. The app runs one job at a time: it sends start, call or emit, answers each host frame
// with a reply, and waits for done. cancel may come at any time.
const (
	kindReady  = "ready"  // worker: it runs, and waits for start
	kindStart  = "start"  // app: Start
	kindCall   = "call"   // app: Name is the function, and Args are its arguments
	kindEmit   = "emit"   // app: Args are for the callbacks of the event luz.Name.Method
	kindCancel = "cancel" // app: interrupt the job ID
	kindHost   = "host"   // worker: the script calls luz.Name.Method(Args)
	kindReply  = "reply"  // app: Value, or Error
	kindDone   = "done"   // worker: the job has ended, with Value or Error
)

// frame is one message: its length in 4 bytes, big endian, and then this as JSON.
type frame struct {
	Kind   string            `json:"kind"`
	ID     uint64            `json:"id,omitempty"` // of the job, in start, call, emit and cancel
	Name   string            `json:"name,omitempty"`
	Method string            `json:"method,omitempty"`
	Args   []json.RawMessage `json:"args,omitempty"`
	Value  json.RawMessage   `json:"value,omitempty"` // none is undefined
	Start  *startFrame       `json:"start,omitempty"`
	Error  *errorFrame       `json:"error,omitempty"`
}

type startFrame struct {
	Source     string              `json:"source"`
	Namespaces map[string][]string `json:"namespaces"` // the methods by namespace
	Events     map[string][]string `json:"events"`     // the same for events
	MaxMemory  uint64              `json:"maxMemory"`
}

// errorFrame is an error. Code names one of codes, or is empty for a ScriptError.
type errorFrame struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Stack   string `json:"stack,omitempty"`
	// Host is the number of the error of a Method, from 1 and never used twice: in a reply that of the error, and in done
	// that of the one that the script did not catch.
	Host int `json:"host,omitempty"`
}

var codes = map[string]error{
	"cancelled": errCancelled, "memory": ErrMemory, "stack": ErrStackDepth, "no-function": ErrNoFunction, "pending": ErrPending,
	"too-large": errFrameTooLarge, "too-deep": errTooDeep, "too-many": errTooMany,
}

// errCancelled is the error of a job after a cancel frame. The app knows why it sent it.
var errCancelled = errors.New("sandbox: cancelled")

func toErrorFrame(err error) *errorFrame {
	var s *ScriptError
	if errors.As(err, &s) {
		f := &errorFrame{Message: s.Message, Stack: s.Stack}
		var h *hostError
		if errors.As(s.cause, &h) {
			f.Host = h.number
		}
		return f
	}
	for code, e := range codes {
		if errors.Is(err, e) {
			return &errorFrame{Code: code}
		}
	}
	return &errorFrame{Message: cut(err.Error())}
}

// encodeFrame returns the bytes of f, with its length. All JSON in f is valid, so the only errors are
// errTooDeep and errFrameTooLarge.
func encodeFrame(f frame) ([]byte, error) {
	b, err := marshal(f)
	if err != nil {
		return nil, errTooDeep
	}
	if len(b) > maxFrameBytes {
		return nil, errFrameTooLarge
	}
	// marshal counts the levels of each value alone, and readFrame those of the whole frame.
	if !json.Valid(b) {
		return nil, errTooDeep
	}
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(b))), b...), nil
}

// marshal is json.Marshal without the escapes for HTML, which make a text up to six times as long.
func marshal(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// tooManyValues tells whether the valid JSON b has more than maxValues values.
func tooManyValues(b []byte) bool {
	n := 1
	for i := 0; i < len(b); i++ {
		switch b[i] {
		case '[', '{', ',':
			n++
		case '"':
			for i++; i < len(b) && b[i] != '"'; i++ {
				if b[i] == '\\' {
					i++
				}
			}
		}
	}
	return n > maxValues
}

func readFrame(r io.Reader) (f frame, err error) {
	var size [4]byte
	if _, err := io.ReadFull(r, size[:]); err != nil {
		return f, err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n > maxFrameBytes {
		return f, errFrameTooLarge
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return f, err
	}
	err = json.Unmarshal(b, &f)
	return f, err
}
