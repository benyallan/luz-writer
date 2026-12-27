package workspace

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

// SessionSchemaVersion is the .luz-workspace.json schema version written by
// Core v1.
const SessionSchemaVersion = "1.0.0"

// LayoutNode types (references/01 §LAYOUT L1).
const (
	LayoutSplit    = "split"
	LayoutTabGroup = "tabGroup"
)

// Split directions. Horizontal places the children side by side, vertical
// stacks them.
const (
	DirectionHorizontal = "horizontal"
	DirectionVertical   = "vertical"
)

// WorkspaceTab kinds.
const (
	TabKindNodeEditor     = "node-editor"
	TabKindPreambleForm   = "preamble-form"
	TabKindExportProfiles = "export-profiles"
	TabKindPluginPanel    = "plugin-panel"
)

// Theme choices of a session. An absent theme follows the system (LW-186).
const (
	ThemeLight = "light"
	ThemeDark  = "dark"
)

// splitSizesTotal is the sum the two sizes of a split must reach, within
// splitSizesTolerance.
const (
	splitSizesTotal     = 100.0
	splitSizesTolerance = 0.01
)

// MaxLayoutDepth is the deepest a layout tree may nest: the root is depth 1, so a tree holds at
// most MaxLayoutDepth-1 splits on any path (LW-192). It is far beyond any usable layout. Both
// Validate and UnmarshalJSON enforce it, the latter before descending, so a crafted deep file
// costs one linear scan, not a deep (and quadratic) decode.
const MaxLayoutDepth = 32

// maxLayoutJSONNesting is the deepest JSON nesting a valid tree's node object can contain: one
// object per layout level, plus a leaf group's tabs array and tab objects.
const maxLayoutJSONNesting = MaxLayoutDepth + 2

// tooDeepMessage is the problem reported for a tree past MaxLayoutDepth.
var tooDeepMessage = fmt.Sprintf("layout nests deeper than %d levels", MaxLayoutDepth)

// ErrInvalidLayout is the cause wrapped by every ValidationError that
// LayoutNode.Validate reports, so callers can test it with errors.Is.
var ErrInvalidLayout = errors.New("invalid layout")

// ErrInvalidSession is the cause wrapped by the ValidationErrors that
// WorkspaceSessionState.Validate reports outside a layout tree (schemaVersion, window ids,
// geometry, ids shared across the session).
var ErrInvalidSession = errors.New("invalid workspace session")

// WorkspaceSessionState mirrors .luz-workspace.json (references/01 §LAYOUT L2,
// D-06). It holds UI state only (I-WS-02).
//
// CompanionWindows always serialises as a JSON array ([] when empty), never
// null.
type WorkspaceSessionState struct {
	SchemaVersion    string                 `json:"schemaVersion"`
	Layout           LayoutNode             `json:"layout"`
	CompanionWindows []CompanionWindowState `json:"companionWindows"`
	ActiveNodeID     string                 `json:"activeNodeId,omitempty"`
	Theme            string                 `json:"theme,omitempty"` // ThemeLight, ThemeDark or "" (follow the system)
}

// MarshalJSON serialises the state, writing a nil CompanionWindows slice as [].
func (s WorkspaceSessionState) MarshalJSON() ([]byte, error) {
	type plain WorkspaceSessionState
	p := plain(s)
	p.CompanionWindows = nonNil(p.CompanionWindows)
	return json.Marshal(p)
}

// Validate checks the whole session (LW-192): schemaVersion is SessionSchemaVersion; the main
// layout and every companion window layout pass LayoutNode's rules; every companion window has
// a non-empty windowId and a positive width and height; theme is a known choice; and every window,
// layout node and tab id is unique across the session (one namespace, as the frontend mints them).
//
// It returns nil or a non-empty ValidationErrors with paths from the session root (for example
// "layout.first.sizes" or "companionWindows[0].geometry.width"). Layout problems wrap
// ErrInvalidLayout; the others wrap ErrInvalidSession.
func (s WorkspaceSessionState) Validate() error {
	var errs ValidationErrors
	if s.SchemaVersion != SessionSchemaVersion {
		errs = append(errs, ValidationError{Path: "schemaVersion",
			Message: fmt.Sprintf("must be %q, got %q", SessionSchemaVersion, s.SchemaVersion), cause: ErrInvalidSession})
	}
	switch s.Theme {
	case "", ThemeLight, ThemeDark:
	default:
		errs = append(errs, ValidationError{Path: "theme",
			Message: fmt.Sprintf("must be %q, %q or absent, got %q", ThemeLight, ThemeDark, s.Theme), cause: ErrInvalidSession})
	}
	seen := map[string]string{}
	claim := func(id, path string) {
		if id == "" {
			return // reported by the owner's own rule
		}
		if first, dup := seen[id]; dup {
			errs = append(errs, ValidationError{Path: path,
				Message: fmt.Sprintf("id %q is already used at %s", id, first), cause: ErrInvalidSession})
			return
		}
		seen[id] = path
	}
	s.Layout.validate("layout", 1, claim, &errs)
	for i, w := range s.CompanionWindows {
		base := "companionWindows[" + strconv.Itoa(i) + "]"
		if strings.TrimSpace(w.WindowID) == "" {
			errs = append(errs, ValidationError{Path: base + ".windowId", Message: "window id is required", cause: ErrInvalidSession})
		}
		claim(w.WindowID, base+".windowId")
		if w.Geometry.Width <= 0 {
			errs = append(errs, ValidationError{Path: base + ".geometry.width",
				Message: "must be positive, got " + strconv.Itoa(w.Geometry.Width), cause: ErrInvalidSession})
		}
		if w.Geometry.Height <= 0 {
			errs = append(errs, ValidationError{Path: base + ".geometry.height",
				Message: "must be positive, got " + strconv.Itoa(w.Geometry.Height), cause: ErrInvalidSession})
		}
		w.Layout.validate(base+".layout", 1, claim, &errs)
	}
	if len(errs) == 0 {
		return nil
	}
	return errs
}

// LayoutNode is the Go mirror of the TS discriminated union
// LayoutNode = SplitPaneNode | TabGroupNode (references/01 §LAYOUT L1).
//
// Type selects which fields are meaningful:
//   - LayoutSplit: ID, Direction, Sizes, First, Second.
//   - LayoutTabGroup: ID, Tabs, ActiveTabID, SyncGroupID.
//
// MarshalJSON writes only the fields of the node's own variant, so the JSON
// matches the TS union exactly.
type LayoutNode struct {
	Type        string         `json:"type"`
	ID          string         `json:"id"`
	Direction   string         `json:"direction,omitempty"`
	Sizes       *[2]float64    `json:"sizes,omitempty"`
	First       *LayoutNode    `json:"first,omitempty"`
	Second      *LayoutNode    `json:"second,omitempty"`
	Tabs        []WorkspaceTab `json:"tabs,omitempty"`
	ActiveTabID *string        `json:"activeTabId"`
	SyncGroupID *string        `json:"syncGroupId"`

	// decodeField and decodeProblem hold what UnmarshalJSON refused (LW-192); Validate reports
	// it. They are empty for a node built in Go or decoded cleanly.
	decodeField   string
	decodeProblem string
}

// splitNodeJSON is the wire shape of TS SplitPaneNode.
type splitNodeJSON struct {
	Type      string      `json:"type"`
	ID        string      `json:"id"`
	Direction string      `json:"direction"`
	Sizes     *[2]float64 `json:"sizes"`
	First     *LayoutNode `json:"first"`
	Second    *LayoutNode `json:"second"`
}

// tabGroupNodeJSON is the wire shape of TS TabGroupNode.
type tabGroupNodeJSON struct {
	Type        string         `json:"type"`
	ID          string         `json:"id"`
	Tabs        []WorkspaceTab `json:"tabs"`
	ActiveTabID *string        `json:"activeTabId"`
	SyncGroupID *string        `json:"syncGroupId"`
}

// MarshalJSON writes the fields of the node's variant and nothing else: a
// split never carries tabs/activeTabId/syncGroupId, and a tab group never
// carries direction/sizes/first/second. A tab group always writes tabs as an
// array and activeTabId/syncGroupId as a string or null. An unknown Type is an
// error.
func (n LayoutNode) MarshalJSON() ([]byte, error) {
	switch n.Type {
	case LayoutSplit:
		return json.Marshal(splitNodeJSON{
			Type:      n.Type,
			ID:        n.ID,
			Direction: n.Direction,
			Sizes:     n.Sizes,
			First:     n.First,
			Second:    n.Second,
		})
	case LayoutTabGroup:
		return json.Marshal(tabGroupNodeJSON{
			Type:        n.Type,
			ID:          n.ID,
			Tabs:        nonNil(n.Tabs),
			ActiveTabID: n.ActiveTabID,
			SyncGroupID: n.SyncGroupID,
		})
	default:
		return nil, fmt.Errorf("workspace: cannot marshal layout node %q: unknown type %q", n.ID, n.Type)
	}
}

// Validate checks n and every node below it. Every node and tab needs a non-empty id, unique
// within the tree, and the tree may nest at most MaxLayoutDepth levels. A split needs a known
// direction, finite non-negative sizes summing to 100±0.01 and both children; a tab group
// needs every tab kind to be known and activeTabId to be null or the id of one of its tabs.
//
// It returns nil or a non-empty ValidationErrors whose paths are relative to n
// (for example "first.second.tabs[1].kind"); each entry wraps
// ErrInvalidLayout.
func (n LayoutNode) Validate() error {
	var errs ValidationErrors
	seen := map[string]string{}
	claim := func(id, path string) {
		if id == "" {
			return
		}
		if first, dup := seen[id]; dup {
			errs = append(errs, ValidationError{Path: path,
				Message: fmt.Sprintf("id %q is already used at %s", id, first), cause: ErrInvalidLayout})
			return
		}
		seen[id] = path
	}
	n.validate("", 1, claim, &errs)
	if len(errs) == 0 {
		return nil
	}
	return errs
}

// validate appends n's problems to errs. depth is n's depth (the root is 1); claim registers an
// id at a path and reports a duplicate.
func (n LayoutNode) validate(path string, depth int, claim func(id, path string), errs *ValidationErrors) {
	add := func(field, msg string) {
		p := field
		if path != "" {
			p = path + "." + field
		}
		*errs = append(*errs, ValidationError{Path: p, Message: msg, cause: ErrInvalidLayout})
	}
	child := func(field string) string {
		if path == "" {
			return field
		}
		return path + "." + field
	}

	if depth > MaxLayoutDepth {
		*errs = append(*errs, ValidationError{Path: path,
			Message: tooDeepMessage, cause: ErrInvalidLayout})
		return
	}
	if n.decodeProblem != "" {
		p := path
		if n.decodeField != "" {
			p = child(n.decodeField)
		}
		*errs = append(*errs, ValidationError{Path: p, Message: n.decodeProblem, cause: ErrInvalidLayout})
		return
	}
	if n.ID == "" {
		add("id", "node id is required")
	}
	claim(n.ID, child("id"))

	switch n.Type {
	case LayoutSplit:
		if n.Direction != DirectionHorizontal && n.Direction != DirectionVertical {
			add("direction", fmt.Sprintf("unknown split direction %q", n.Direction))
		}
		if n.Sizes == nil {
			add("sizes", "split sizes are required")
		} else if a, b := n.Sizes[0], n.Sizes[1]; !(a >= 0 && b >= 0) || math.IsInf(a, 0) || math.IsInf(b, 0) {
			add("sizes", "split sizes must be finite and non-negative, got "+
				strconv.FormatFloat(a, 'g', -1, 64)+", "+strconv.FormatFloat(b, 'g', -1, 64))
		} else if sum := a + b; math.Abs(sum-splitSizesTotal) > splitSizesTolerance {
			add("sizes", "split sizes must sum to 100, got "+strconv.FormatFloat(sum, 'g', -1, 64))
		}
		if n.First == nil {
			add("first", "split first child is required")
		} else {
			n.First.validate(child("first"), depth+1, claim, errs)
		}
		if n.Second == nil {
			add("second", "split second child is required")
		} else {
			n.Second.validate(child("second"), depth+1, claim, errs)
		}
	case LayoutTabGroup:
		activeFound := false
		for i, t := range n.Tabs {
			tp := "tabs[" + strconv.Itoa(i) + "]"
			if t.ID == "" {
				add(tp+".id", "tab id is required")
			}
			claim(t.ID, child(tp+".id"))
			if !validTabKind(t.Kind) {
				add(tp+".kind", fmt.Sprintf("unknown tab kind %q", t.Kind))
			}
			if n.ActiveTabID != nil && t.ID == *n.ActiveTabID {
				activeFound = true
			}
		}
		if n.ActiveTabID != nil && !activeFound {
			add("activeTabId", fmt.Sprintf("active tab %q is not one of the group's tabs", *n.ActiveTabID))
		}
	default:
		add("type", fmt.Sprintf("unknown layout node type %q", n.Type))
	}
}

// layoutKeys are the JSON fields each LayoutNode variant may carry (the TS union).
var layoutKeys = map[string][]string{
	LayoutSplit:    {"type", "id", "direction", "sizes", "first", "second"},
	LayoutTabGroup: {"type", "id", "tabs", "activeTabId", "syncGroupId"},
}

// UnmarshalJSON decodes a node strictly (LW-192): the type must be known, the object may carry
// only its own variant's fields (a split with "tabs", or a tab group with "sizes", is refused,
// as is any unknown field), and a split's sizes must hold exactly two numbers.
//
// A node that breaks these rules does not fail decoding: it decodes as a bare node (type and id
// only, when readable) that records the problem, and Validate reports it, wrapping
// ErrInvalidLayout, at the node's path. LoadSession and SaveSession validate, so the file is
// reset or the save refused all the same; but a bridge call carrying such a node still reaches
// its Go method and returns ERR_VALIDATION_FAILED, where a decoding error would leave the
// caller's promise unanswered (Wails v2 drops calls whose arguments fail to decode).
//
// JSON null is a no-op, as encoding/json expects: a null layout decodes as the zero node and
// Validate reports its empty type.
func (n *LayoutNode) UnmarshalJSON(data []byte) error {
	if string(bytes.TrimSpace(data)) == "null" {
		return nil
	}
	field, problem := "", ""
	if jsonNesting(data) > maxLayoutJSONNesting {
		problem = tooDeepMessage // not decoded: see MaxLayoutDepth
	} else {
		field, problem = n.decodeStrict(data)
	}
	if problem == "" {
		return nil
	}
	var head struct {
		Type any `json:"type"`
		ID   any `json:"id"`
	}
	_ = json.Unmarshal(data, &head)
	typ, _ := head.Type.(string)
	id, _ := head.ID.(string)
	*n = LayoutNode{Type: typ, ID: id, decodeField: field, decodeProblem: problem}
	return nil
}

// jsonNesting returns the deepest nesting of objects and arrays in data, in one linear pass
// that skips string contents. It assumes data is syntactically valid JSON (encoding/json checks
// that before any UnmarshalJSON runs).
func jsonNesting(data []byte) int {
	depth, deepest := 0, 0
	inString, escaped := false, false
	for _, c := range data {
		switch {
		case inString:
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				inString = false
			}
		case c == '"':
			inString = true
		case c == '{' || c == '[':
			depth++
			deepest = max(deepest, depth)
		case c == '}' || c == ']':
			depth--
		}
	}
	return deepest
}

// decodeStrict decodes data into n. On a problem it returns the field it is about ("" for the
// node itself) and a message, and n must be discarded.
func (n *LayoutNode) decodeStrict(data []byte) (field, problem string) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return "", "layout node must be a JSON object"
	}
	var typ string
	if raw, ok := fields["type"]; !ok {
		return "type", "layout node type is required"
	} else if err := json.Unmarshal(raw, &typ); err != nil {
		return "type", "layout node type must be a string"
	}
	allowed, ok := layoutKeys[typ]
	if !ok {
		return "type", fmt.Sprintf("unknown layout node type %q", typ)
	}
	keys := slices.Sorted(maps.Keys(fields))
	for _, k := range keys {
		if !slices.Contains(allowed, k) {
			return k, fmt.Sprintf("field %q is not allowed on a %s node", k, typ)
		}
	}
	strict := func(v any) error {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		return dec.Decode(v)
	}
	switch typ {
	case LayoutSplit:
		var w struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Direction string          `json:"direction"`
			Sizes     json.RawMessage `json:"sizes"`
			First     *LayoutNode     `json:"first"`
			Second    *LayoutNode     `json:"second"`
		}
		if err := strict(&w); err != nil {
			return "", "malformed split: " + err.Error()
		}
		*n = LayoutNode{Type: typ, ID: w.ID, Direction: w.Direction, First: w.First, Second: w.Second}
		if len(w.Sizes) > 0 && string(w.Sizes) != "null" {
			var sz []float64
			if err := json.Unmarshal(w.Sizes, &sz); err != nil {
				return "sizes", "split sizes must be an array of 2 numbers"
			}
			if len(sz) != 2 {
				return "sizes", "split sizes must hold 2 numbers, got " + strconv.Itoa(len(sz))
			}
			n.Sizes = &[2]float64{sz[0], sz[1]}
		}
	case LayoutTabGroup:
		var w tabGroupNodeJSON
		if err := strict(&w); err != nil {
			return "", "malformed tab group: " + err.Error()
		}
		*n = LayoutNode{Type: typ, ID: w.ID, Tabs: w.Tabs, ActiveTabID: w.ActiveTabID, SyncGroupID: w.SyncGroupID}
	}
	return "", ""
}

func validTabKind(kind string) bool {
	switch kind {
	case TabKindNodeEditor, TabKindPreambleForm, TabKindExportProfiles, TabKindPluginPanel:
		return true
	}
	return false
}

// WorkspaceTab is one tab of a tab group (references/01 §LAYOUT L1). Kind is
// one of the TabKind* constants.
type WorkspaceTab struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	TargetID string `json:"targetId"`
	Title    string `json:"title"`
	Pinned   bool   `json:"pinned"`
}

// CompanionWindowState is one popped-out companion window and its own layout
// tree (references/01 §LAYOUT L2).
type CompanionWindowState struct {
	WindowID string         `json:"windowId"`
	Layout   LayoutNode     `json:"layout"`
	Geometry WindowGeometry `json:"geometry"`
}

// WindowGeometry is a companion window's position and size.
type WindowGeometry struct {
	X           int    `json:"x"`
	Y           int    `json:"y"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	MonitorHint string `json:"monitorHint,omitempty"`
}
