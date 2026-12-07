package ast

import (
	"encoding/json"
	"math"

	"github.com/benyallan/luz-writer/internal/domain/workspace"
)

// Core block attr keys (references/02 §BLOCK ATTRS), valid on paragraph,
// heading, blockquote and semanticContainer.
const (
	AttrRole         = "role"
	AttrIncludeInToc = "includeInToc"
	AttrTocLevel     = "tocLevel"
	AttrTocTitle     = "tocTitle"
	AttrAnchorID     = "anchorId"
	AttrTextColor    = "textColor"
	AttrTextAlign    = "textAlign"
	AttrPluginData   = "pluginData"
)

// Core block roles. Plugins may add further roles (EP-03).
const (
	RoleNone       = "none"
	RoleChapter    = "chapter"
	RoleSection    = "section"
	RoleSubsection = "subsection"
	RoleEpigraph   = "epigraph"
	RoleVerse      = "verse"
)

// textAlign values.
const (
	TextAlignInherit = "inherit"
	TextAlignLeft    = "left"
	TextAlignCenter  = "center"
	TextAlignRight   = "right"
	TextAlignJustify = "justify"
)

// Spec defaults for core block attrs.
const (
	DefaultRole      = RoleNone
	DefaultTocLevel  = 1
	DefaultTextAlign = TextAlignInherit
)

// BlockAttrs is the typed view of the core block attrs of a node.
// Nil pointers mean the attr is null or absent.
type BlockAttrs struct {
	Role         string
	IncludeInToc bool
	TocLevel     int
	TocTitle     *string
	AnchorID     *string
	TextColor    *string
	TextAlign    string
	PluginData   workspace.PluginDataMap
}

// ParseBlockAttrs reads the core block attrs of n, applying the spec defaults
// (role "none", includeInToc false, tocLevel 1, nullable strings nil,
// textAlign "inherit") for every key that is absent, null or of the wrong JSON
// type. It does not validate values (that is the validator's job) and never
// mutates n: PluginData is a deep copy of attrs.pluginData.
func ParseBlockAttrs(n Node) BlockAttrs {
	a := BlockAttrs{
		Role:      DefaultRole,
		TocLevel:  DefaultTocLevel,
		TextAlign: DefaultTextAlign,
	}
	attrs := n.Attrs
	if s, ok := attrs[AttrRole].(string); ok && s != "" {
		a.Role = s
	}
	if b, ok := attrs[AttrIncludeInToc].(bool); ok {
		a.IncludeInToc = b
	}
	if lvl, ok := intAttr(attrs[AttrTocLevel]); ok {
		a.TocLevel = lvl
	}
	a.TocTitle = stringPtrAttr(attrs[AttrTocTitle])
	a.AnchorID = stringPtrAttr(attrs[AttrAnchorID])
	a.TextColor = stringPtrAttr(attrs[AttrTextColor])
	if s, ok := attrs[AttrTextAlign].(string); ok && s != "" {
		a.TextAlign = s
	}
	a.PluginData = PluginDataAttr(attrs)
	return a
}

// PluginDataAttr returns a deep copy of attrs.pluginData as a PluginDataMap,
// or nil when it is absent or not an object. Namespaces whose value is not an
// object are skipped.
func PluginDataAttr(attrs map[string]any) workspace.PluginDataMap {
	raw, ok := attrs[AttrPluginData].(map[string]any)
	if !ok {
		return nil
	}
	m := make(workspace.PluginDataMap, len(raw))
	for ns, v := range raw {
		obj, ok := v.(map[string]any)
		if !ok {
			continue
		}
		m[ns] = obj
	}
	return m.Clone()
}

func stringPtrAttr(v any) *string {
	s, ok := v.(string)
	if !ok {
		return nil
	}
	return &s
}

// intAttr accepts the integral number forms a decoded attr may take
// (json.Number from NodeDocument decoding, float64 from plain json.Unmarshal,
// int from Go-built nodes).
func intAttr(v any) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case json.Number:
		i, err := t.Int64()
		if err != nil || i < math.MinInt32 || i > math.MaxInt32 {
			return 0, false
		}
		return int(i), true
	case float64:
		if t != math.Trunc(t) || t < math.MinInt32 || t > math.MaxInt32 {
			return 0, false
		}
		return int(t), true
	default:
		return 0, false
	}
}
