package workspace

import "encoding/json"

// SchemaVersion is the project.luz.json schema version written by Core v1.
const SchemaVersion = "1.0.0"

// BuildComposition modes (D-01: "split_per_node" is canonical).
const (
	ModeMerged       = "merged"
	ModeSplitPerNode = "split_per_node"
)

// CompositionSelection strategies.
const (
	StrategyAll      = "all"
	StrategyExplicit = "explicit"
)

// ProjectManifest mirrors project.luz.json (references/01 §MANIFEST).
//
// Authors, Tree, Compositions and ExportProfiles always serialise as JSON
// arrays ([] when empty), never null.
type ProjectManifest struct {
	SchemaVersion   string              `json:"schemaVersion"`
	ProjectID       string              `json:"projectId"`
	Title           string              `json:"title"`
	Subtitle        string              `json:"subtitle,omitempty"`
	Authors         []Author            `json:"authors"`
	DefaultLanguage string              `json:"defaultLanguage"`
	EngineConfig    EngineConfiguration `json:"engineConfig"`
	Tree            []NodeItem          `json:"tree"`
	Compositions    []BuildComposition  `json:"compositions"`
	ExportProfiles  []ExportProfile     `json:"exportProfiles"`
	PluginData      PluginDataMap       `json:"pluginData,omitempty"`
}

// MarshalJSON serialises the manifest, writing nil slices as [].
func (m ProjectManifest) MarshalJSON() ([]byte, error) {
	type plain ProjectManifest
	p := plain(m)
	p.Authors = nonNil(p.Authors)
	p.Tree = nonNil(p.Tree)
	p.Compositions = nonNil(p.Compositions)
	p.ExportProfiles = nonNil(p.ExportProfiles)
	return json.Marshal(p)
}

// Author is one entry of ProjectManifest.Authors.
type Author struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

// EngineConfiguration is the project-level TeX engine configuration (D-06 derived).
// CustomPreambleFile is nil when no custom preamble is set (serialised as null).
type EngineConfiguration struct {
	DefaultEngine      string         `json:"defaultEngine"`
	PreambleOptions    map[string]any `json:"preambleOptions"`
	CustomPreambleFile *string        `json:"customPreambleFile"`
}

// MarshalJSON serialises the configuration, writing a nil PreambleOptions as {} (LW-115).
func (c EngineConfiguration) MarshalJSON() ([]byte, error) {
	type plain EngineConfiguration
	p := plain(c)
	if p.PreambleOptions == nil {
		p.PreambleOptions = map[string]any{}
	}
	return json.Marshal(p)
}

// NodeItem is one node of the N-level project tree. HasContent=true means the
// node owns nodes/<id>.ast.json; a node may have content and children at once.
//
// Children always serialises as a JSON array ([] when empty), never null.
type NodeItem struct {
	ID                      string        `json:"id"`
	Title                   string        `json:"title"`
	Slug                    string        `json:"slug"`
	Role                    string        `json:"role,omitempty"`
	HasContent              bool          `json:"hasContent"`
	ExcludeFromDefaultBuild bool          `json:"excludeFromDefaultBuild"`
	PluginData              PluginDataMap `json:"pluginData,omitempty"`
	Children                []NodeItem    `json:"children"`
}

// MarshalJSON serialises the node, writing a nil Children slice as [].
func (n NodeItem) MarshalJSON() ([]byte, error) {
	type plain NodeItem
	p := plain(n)
	p.Children = nonNil(p.Children)
	return json.Marshal(p)
}

// BuildComposition is a named selection of tree nodes compiled together.
// Mode is ModeMerged or ModeSplitPerNode.
type BuildComposition struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	Mode      string               `json:"mode"`
	Selection CompositionSelection `json:"selection"`
}

// CompositionSelection selects the nodes of a BuildComposition.
// Strategy is StrategyAll or StrategyExplicit.
//
// NodeIDs always serialises as a JSON array ([] when empty), never null.
type CompositionSelection struct {
	Strategy           string   `json:"strategy"`
	NodeIDs            []string `json:"nodeIds"`
	RespectExcludeFlag bool     `json:"respectExcludeFlag"`
}

// MarshalJSON serialises the selection, writing a nil NodeIDs slice as [].
func (s CompositionSelection) MarshalJSON() ([]byte, error) {
	type plain CompositionSelection
	p := plain(s)
	p.NodeIDs = nonNil(p.NodeIDs)
	return json.Marshal(p)
}

// nonNil returns s, or an empty non-nil slice when s is nil, so that
// encoding/json writes [] instead of null.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
