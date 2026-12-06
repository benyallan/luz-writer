package workspace

import (
	"bytes"
	"encoding/json"
)

// PluginDataMap holds plugin-owned data keyed by reverse-DNS plugin id. Core
// never interprets it: every namespace, known or unknown, is preserved intact
// on read, move and write.
//
// Numbers inside the map are decoded as json.Number so that values such as
// 64-bit integers survive a round trip without float64 precision loss.
type PluginDataMap map[string]map[string]any

// Namespace returns the data owned by plugin id, or nil when it has none.
func (m PluginDataMap) Namespace(id string) map[string]any {
	return m[id]
}

// Clone returns a deep copy of m: nested maps and slices are copied, so
// mutating the clone never affects m. Clone of a nil map is nil.
func (m PluginDataMap) Clone() PluginDataMap {
	if m == nil {
		return nil
	}
	out := make(PluginDataMap, len(m))
	for id, ns := range m {
		if ns == nil {
			out[id] = nil
			continue
		}
		out[id] = cloneObject(ns)
	}
	return out
}

// UnmarshalJSON decodes the map keeping numbers as json.Number (lossless).
func (m *PluginDataMap) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var raw map[string]map[string]any
	if err := dec.Decode(&raw); err != nil {
		return err
	}
	*m = raw
	return nil
}

func cloneObject(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = cloneValue(v)
	}
	return dst
}

func cloneValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		if t == nil {
			return t
		}
		return cloneObject(t)
	case []any:
		if t == nil {
			return t
		}
		dst := make([]any, len(t))
		for i, e := range t {
			dst[i] = cloneValue(e)
		}
		return dst
	default:
		// JSON scalars (string, bool, float64, json.Number, nil) are values.
		return v
	}
}
