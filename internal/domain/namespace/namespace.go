// Package namespace holds the one rule for the namespaces of Core and of plugins (D-25).
package namespace

import "strings"

// Core is the namespace of Core, the only one with a single segment.
const Core = "core"

// Valid reports whether ns is a namespace: Core, or the id of a plugin (ValidPluginID).
func Valid(ns string) bool {
	return ns == Core || ValidPluginID(ns)
}

// ValidPluginID reports whether id is a reverse-DNS plugin id: two or more segments separated by
// dots, each valid for ValidSegment, for example "com.example.my-plugin".
func ValidPluginID(id string) bool {
	n := 0
	for seg := range strings.SplitSeq(id, ".") {
		if !ValidSegment(seg) {
			return false
		}
		n++
	}
	return n >= 2
}

// ValidSegment reports whether s is one or more of the characters [a-z0-9-].
func ValidSegment(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return s != ""
}
