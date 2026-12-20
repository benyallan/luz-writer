package solver

import (
	"fmt"
	"strings"
)

// IssueUnknownLanguage: the project language has no babel counterpart among the choices of
// core.babel (D-43). The option keeps its catalog default. OptionA is core.babel. Severity is
// SeverityWarning.
const IssueUnknownLanguage = "UNKNOWN_LANGUAGE"

// BabelLanguage returns the core.babel choice for a BCP 47 language tag, ignoring case (D-43):
// pt-PT is "portuguese", any other pt tag "brazilian", and en, es, fr, de and it tags map by
// their primary subtag. German is "ngerman": babel's "german" is the pre-1996 orthography. ok
// is false for any other tag.
func BabelLanguage(tag string) (name string, ok bool) {
	// "_" is not BCP 47, but hand-edited files use it ("pt_PT").
	subtags := strings.Split(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(tag)), "_", "-"), "-")
	switch subtags[0] {
	case "pt":
		for _, s := range subtags[1:] {
			if len(s) == 1 { // an extension or private-use part follows: no region in it
				break
			}
			if s == "pt" {
				return "portuguese", true
			}
		}
		return "brazilian", true
	case "en":
		return "english", true
	case "es":
		return "spanish", true
	case "fr":
		return "french", true
	case "de":
		return "ngerman", true
	case "it":
		return "italian", true
	}
	return "", false
}

// applyLanguage makes the babel language of tag the DefaultValue of core.babel in opts, which
// must be the caller's own copies. An empty tag or a catalog without core.babel changes
// nothing. A tag without a counterpart, or whose counterpart is not a choice of the option,
// changes nothing either and returns an IssueUnknownLanguage warning.
func applyLanguage(opts []PreambleOption, tag string) []ValidationIssue {
	if strings.TrimSpace(tag) == "" {
		return nil
	}
	for i := range opts {
		if opts[i].ID != CoreBabelID {
			continue
		}
		if name, ok := BabelLanguage(tag); ok {
			for _, c := range opts[i].Choices {
				if c.Value == name {
					opts[i].DefaultValue = name
					return nil
				}
			}
		}
		return []ValidationIssue{{
			Severity: SeverityWarning,
			Code:     IssueUnknownLanguage,
			Message: fmt.Sprintf("the project language %q has no matching document language; %v is used unless you choose one",
				tag, opts[i].DefaultValue),
			OptionA: CoreBabelID,
		}}
	}
	return nil
}
