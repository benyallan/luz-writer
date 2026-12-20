package workspace

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
)

// maxSafeInteger is JavaScript's Number.MAX_SAFE_INTEGER, 2^53-1.
const maxSafeInteger = 1<<53 - 1

// maxNumberText bounds the number quoted in an error: a JSON number can have any length.
const maxNumberText = 40

// FindUnsafeNumber looks in plugin data for a number outside ±(2^53-1). The frontend's JSON.parse
// cannot hold such an integer exactly, so it would come back rounded: it must be stored as a
// string (D-47). v is a JSON-shaped value, as decoded by PluginDataMap or NodeDocument. The
// first such number is returned, with object keys in alphabetical order, as the path below v
// (".id" or ".list[2].id", empty when v is the number itself) and its text, cut when it is long.
func FindUnsafeNumber(v any) (path, number string, found bool) {
	path, number, found = findUnsafeNumber(v)
	if len(number) > maxNumberText {
		number = number[:maxNumberText] + "..."
	}
	return path, number, found
}

func findUnsafeNumber(v any) (path, number string, found bool) {
	switch t := v.(type) {
	case map[string]any:
		for _, k := range slices.Sorted(maps.Keys(t)) {
			if p, n, ok := findUnsafeNumber(t[k]); ok {
				return "." + k + p, n, true
			}
		}
	case []any:
		for i, e := range t {
			if p, n, ok := findUnsafeNumber(e); ok {
				return fmt.Sprintf("[%d]%s", i, p), n, true
			}
		}
	case json.Number:
		// Every float64 beyond 2^53 is an integer, and a range error means a larger one still.
		f, _ := strconv.ParseFloat(t.String(), 64)
		return "", t.String(), math.Abs(f) > maxSafeInteger
	case float64:
		return "", strconv.FormatFloat(t, 'f', -1, 64), math.Abs(t) > maxSafeInteger
	case int:
		return "", strconv.Itoa(t), t > maxSafeInteger || t < -maxSafeInteger
	case int64:
		return "", strconv.FormatInt(t, 10), t > maxSafeInteger || t < -maxSafeInteger
	case uint64:
		return "", strconv.FormatUint(t, 10), t > maxSafeInteger
	}
	return "", "", false
}
