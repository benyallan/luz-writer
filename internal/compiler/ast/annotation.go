package ast

import (
	"encoding/json"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// Annotation author types.
const (
	AuthorTypeUser   = "user"
	AuthorTypePlugin = "plugin"
)

// Annotation kinds.
const (
	KindComment    = "comment"
	KindSuggestion = "suggestion"
)

// Suggestion statuses of an EP-06 proposal (D-31).
const (
	StatusPending  = "pending"
	StatusAccepted = "accepted"
	StatusRejected = "rejected"
)

// Annotation is an internal review note anchored to an annotationAnchor inline
// node (AnchorID = annotationAnchor.attrs.id). It never reaches the output.
//
// OriginalText, ProposedText, Rationale and Status hold an EP-06 proposal (D-31). They are
// allowed only when Kind is "suggestion", and they are omitted from the JSON when empty, so
// documents written before D-31 round-trip unchanged.
//
// PluginData always serialises as an object ({} when empty), never null.
type Annotation struct {
	ID         string                  `json:"id"`
	Layer      string                  `json:"layer"`
	AnchorID   string                  `json:"anchorId"`
	AuthorType string                  `json:"authorType"`
	AuthorID   string                  `json:"authorId"`
	Kind       string                  `json:"kind"`
	Body       string                  `json:"body"`
	Resolved   bool                    `json:"resolved"`
	PluginData workspace.PluginDataMap `json:"pluginData"`

	OriginalText string `json:"originalText,omitempty"`
	ProposedText string `json:"proposedText,omitempty"`
	Rationale    string `json:"rationale,omitempty"`
	Status       string `json:"status,omitempty"` // pending|accepted|rejected
}

// MarshalJSON serialises the annotation, writing a nil PluginData as {}.
func (a Annotation) MarshalJSON() ([]byte, error) {
	type plain Annotation
	p := plain(a)
	p.PluginData = nonNilPluginData(p.PluginData)
	return json.Marshal(p)
}

func nonNilPluginData(m workspace.PluginDataMap) workspace.PluginDataMap {
	if m == nil {
		return workspace.PluginDataMap{}
	}
	return m
}
