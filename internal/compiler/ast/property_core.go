package ast

import "strconv"

// CoreProperties returns the Core Inspector schema (references/02 §BLOCK ATTRS, §INLINE MARKS):
// 7 block descriptors (role, includeInToc, tocLevel, tocTitle, anchorId, textColor, textAlign)
// followed by 2 semanticSpan descriptors (textColor, anchorId). Every call returns a fresh deep
// copy, so callers may modify the result.
//
// Values follow the attr types the validator (LW-014) accepts: nullable strings default to nil.
// tocLevel (D-26) stores an integer 1..4 and its defaultValue is the number 1, while its select
// options carry the decimal strings "1".."4" (PropertyOption.Value is a string): the Inspector
// shows String(value) and writes Number(option.value) back to attrs.tocLevel.
//
// There is no span role descriptor (D-27): Core declares no span roles, and free-text role input
// is not allowed. LW-070 adds a span role select once a plugin contributes a span role.
func CoreProperties() []PropertyDescriptor {
	return []PropertyDescriptor{
		// Block attrs.
		{
			Key: AttrRole, Namespace: NamespaceCore, Target: TargetBlock, Group: GroupStructure,
			Label:       "Role",
			Description: "Structural role of the block (chapter, section, epigraph, ...).",
			Control:     ControlSelect, DefaultValue: DefaultRole,
			Options: []PropertyOption{
				{Value: RoleNone, Label: "None"},
				{Value: RoleChapter, Label: "Chapter"},
				{Value: RoleSection, Label: "Section"},
				{Value: RoleSubsection, Label: "Subsection"},
				{Value: RoleEpigraph, Label: "Epigraph"},
				{Value: RoleVerse, Label: "Verse"},
			},
		},
		{
			Key: AttrIncludeInToc, Namespace: NamespaceCore, Target: TargetBlock, Group: GroupStructure,
			Label:       "Include in table of contents",
			Description: "List this block in the table of contents.",
			Control:     ControlToggle, DefaultValue: false,
		},
		{
			Key: AttrTocLevel, Namespace: NamespaceCore, Target: TargetBlock, Group: GroupStructure,
			Label:       "Table of contents level",
			Description: "Level of the table of contents entry.",
			Control:     ControlSelect, DefaultValue: DefaultTocLevel,
			Options: []PropertyOption{
				{Value: strconv.Itoa(1), Label: "Chapter"},
				{Value: strconv.Itoa(2), Label: "Section"},
				{Value: strconv.Itoa(3), Label: "Subsection"},
				{Value: strconv.Itoa(4), Label: "Subsubsection"},
			},
			VisibleWhen: &VisibleWhen{Key: AttrIncludeInToc, Equals: true},
		},
		{
			Key: AttrTocTitle, Namespace: NamespaceCore, Target: TargetBlock, Group: GroupStructure,
			Label:       "Table of contents title",
			Description: "Title used in the table of contents and headers. Empty uses the block text.",
			Control:     ControlText, DefaultValue: nil,
		},
		{
			Key: AttrAnchorID, Namespace: NamespaceCore, Target: TargetBlock, Group: GroupLinks,
			Label:       "Anchor id",
			Description: "Cross-reference target id. Allowed characters: A-Z a-z 0-9 . _ : -",
			Control:     ControlText, DefaultValue: nil,
		},
		{
			Key: AttrTextColor, Namespace: NamespaceCore, Target: TargetBlock, Group: GroupAppearance,
			Label:   "Text color",
			Control: ControlColor, DefaultValue: nil,
		},
		{
			Key: AttrTextAlign, Namespace: NamespaceCore, Target: TargetBlock, Group: GroupAppearance,
			Label:   "Text alignment",
			Control: ControlSelect, DefaultValue: DefaultTextAlign,
			Options: []PropertyOption{
				{Value: TextAlignInherit, Label: "Inherit"},
				{Value: TextAlignLeft, Label: "Left"},
				{Value: TextAlignCenter, Label: "Center"},
				{Value: TextAlignRight, Label: "Right"},
				{Value: TextAlignJustify, Label: "Justify"},
			},
		},
		// semanticSpan attrs.
		{
			Key: AttrTextColor, Namespace: NamespaceCore, Target: TargetSpan, Group: GroupAppearance,
			Label:   "Text color",
			Control: ControlColor, DefaultValue: nil,
		},
		{
			Key: AttrAnchorID, Namespace: NamespaceCore, Target: TargetSpan, Group: GroupLinks,
			Label:       "Anchor id",
			Description: "Cross-reference target id. Allowed characters: A-Z a-z 0-9 . _ : -",
			Control:     ControlText, DefaultValue: nil,
		},
	}
}

// isCoreKey reports whether key is a core attr of target that the Inspector edits.
func isCoreKey(target, key string) bool {
	switch target {
	case TargetBlock:
		switch key {
		case AttrRole, AttrIncludeInToc, AttrTocLevel, AttrTocTitle, AttrAnchorID, AttrTextColor, AttrTextAlign:
			return true
		}
	case TargetSpan:
		switch key {
		case AttrTextColor, AttrAnchorID: // no span role in Core (D-27)
			return true
		}
	}
	return false
}
