package workspace

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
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

// splitSizesTotal is the sum the two sizes of a split must reach, within
// splitSizesTolerance.
const (
	splitSizesTotal     = 100.0
	splitSizesTolerance = 0.01
)

// ErrInvalidLayout is the cause wrapped by every ValidationError that
// LayoutNode.Validate reports, so callers can test it with errors.Is.
var ErrInvalidLayout = errors.New("invalid layout")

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
}

// MarshalJSON serialises the state, writing a nil CompanionWindows slice as [].
func (s WorkspaceSessionState) MarshalJSON() ([]byte, error) {
	type plain WorkspaceSessionState
	p := plain(s)
	p.CompanionWindows = nonNil(p.CompanionWindows)
	return json.Marshal(p)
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

// Validate checks n and every node below it. A split needs a known direction,
// sizes summing to 100±0.01 and both children; a tab group needs every tab
// kind to be known and activeTabId to be null or the id of one of its tabs.
//
// It returns nil or a non-empty ValidationErrors whose paths are relative to n
// (for example "first.second.tabs[1].kind"); each entry wraps
// ErrInvalidLayout.
func (n LayoutNode) Validate() error {
	var errs ValidationErrors
	n.validate("", &errs)
	if len(errs) == 0 {
		return nil
	}
	return errs
}

func (n LayoutNode) validate(path string, errs *ValidationErrors) {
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

	switch n.Type {
	case LayoutSplit:
		if n.Direction != DirectionHorizontal && n.Direction != DirectionVertical {
			add("direction", fmt.Sprintf("unknown split direction %q", n.Direction))
		}
		if n.Sizes == nil {
			add("sizes", "split sizes are required")
		} else if sum := n.Sizes[0] + n.Sizes[1]; math.IsNaN(sum) || math.Abs(sum-splitSizesTotal) > splitSizesTolerance {
			add("sizes", "split sizes must sum to 100, got "+strconv.FormatFloat(sum, 'g', -1, 64))
		}
		if n.First == nil {
			add("first", "split first child is required")
		} else {
			n.First.validate(child("first"), errs)
		}
		if n.Second == nil {
			add("second", "split second child is required")
		} else {
			n.Second.validate(child("second"), errs)
		}
	case LayoutTabGroup:
		activeFound := false
		for i, t := range n.Tabs {
			if !validTabKind(t.Kind) {
				add("tabs["+strconv.Itoa(i)+"].kind", fmt.Sprintf("unknown tab kind %q", t.Kind))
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
