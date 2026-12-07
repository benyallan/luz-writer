package ast

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// SchemaVersion is the nodes/<id>.ast.json schema version written by Core v1.
const SchemaVersion = "1.0.0"

// NodeDocument mirrors nodes/<id>.ast.json (references/02 §FILE, D-06).
//
// Annotations always serialises as an array and PluginData as an object,
// never null.
type NodeDocument struct {
	SchemaVersion string                  `json:"schemaVersion"`
	NodeID        string                  `json:"nodeId"`
	Doc           Node                    `json:"doc"`
	Annotations   []Annotation            `json:"annotations"`
	PluginData    workspace.PluginDataMap `json:"pluginData"`
}

// Document is an alias of NodeDocument for consumers that name it ast.Document.
type Document = NodeDocument

// NewEmptyDocument returns a document for nodeID whose doc holds one empty
// paragraph, with no annotations and empty pluginData.
func NewEmptyDocument(nodeID string) NodeDocument {
	return NodeDocument{
		SchemaVersion: SchemaVersion,
		NodeID:        nodeID,
		Doc: Node{
			Type:    NodeDoc,
			Content: []Node{{Type: NodeParagraph}},
		},
		Annotations: []Annotation{},
		PluginData:  workspace.PluginDataMap{},
	}
}

// MarshalJSON serialises the document, writing nil Annotations as [] and nil
// PluginData as {}.
func (d NodeDocument) MarshalJSON() ([]byte, error) {
	type plain NodeDocument
	p := plain(d)
	if p.Annotations == nil {
		p.Annotations = []Annotation{}
	}
	p.PluginData = nonNilPluginData(p.PluginData)
	return json.Marshal(p)
}

// UnmarshalJSON decodes the document keeping every number inside attrs as
// json.Number, so values such as 64-bit integers in unknown or plugin attrs
// survive a round trip without float64 precision loss.
func (d *NodeDocument) UnmarshalJSON(data []byte) error {
	type plain NodeDocument
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var p plain
	if err := dec.Decode(&p); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("ast: trailing data after node document")
	}
	*d = NodeDocument(p)
	return nil
}
