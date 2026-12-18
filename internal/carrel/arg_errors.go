package carrel

import (
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// invalidArguments is the answer to arguments a tool's schema refuses (#1923).
// It names the first field at fault, the rule it breaks and what the rule
// allows, so an agent can correct the call and the console can say it in the
// page's language next to the field. details keeps the validator's own text.
//
//	field   the argument, with a dot before an index or a nested name
//	rule    min_length, max_length, minimum, maximum, required, enum, type,
//	        pattern, unknown, min_items, max_items, unique, format or other
//	min, max, allowed, type, chars, first, got: what the rule allows, and
//	        the length or value it got, when the rule has one
func invalidArguments(err error) D {
	out := D{"code": "invalid", "message": "Invalid tool arguments", "details": err.Error()}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return out
	}
	leaf := firstLeaf(ve)
	path := append([]string{}, leaf.InstanceLocation...)
	at := func(more ...string) string { return strings.Join(append(path, more...), ".") }
	field := at()
	var why string
	switch k := leaf.ErrorKind.(type) {
	case *kind.MinLength:
		out["rule"], out["min"], out["got"] = "min_length", k.Want, k.Got
		why = fmt.Sprintf("%s needs at least %d characters; it has %d", field, k.Want, k.Got)
	case *kind.MaxLength:
		out["rule"], out["max"], out["got"] = "max_length", k.Want, k.Got
		why = fmt.Sprintf("%s takes at most %d characters; it has %d", field, k.Want, k.Got)
	case *kind.Minimum:
		out["rule"], out["min"] = "minimum", ratNumber(k.Want)
		why = fmt.Sprintf("%s must be at least %v", field, ratNumber(k.Want))
	case *kind.ExclusiveMinimum:
		out["rule"], out["min"] = "minimum", ratNumber(k.Want)
		why = fmt.Sprintf("%s must be more than %v", field, ratNumber(k.Want))
	case *kind.Maximum:
		out["rule"], out["max"] = "maximum", ratNumber(k.Want)
		why = fmt.Sprintf("%s must be at most %v", field, ratNumber(k.Want))
	case *kind.ExclusiveMaximum:
		out["rule"], out["max"] = "maximum", ratNumber(k.Want)
		why = fmt.Sprintf("%s must be less than %v", field, ratNumber(k.Want))
	case *kind.Required:
		field = at(k.Missing[0])
		out["rule"] = "required"
		why = fmt.Sprintf("%s is required", field)
	case *kind.AdditionalProperties:
		field = at(k.Properties[0])
		out["rule"] = "unknown"
		why = fmt.Sprintf("%s is not an argument here", field)
	case *kind.Enum:
		out["rule"], out["allowed"] = "enum", k.Want
		why = fmt.Sprintf("%s must be one of %s", field, joinAny(k.Want))
	case *kind.Const:
		out["rule"], out["allowed"] = "enum", []any{k.Want}
		why = fmt.Sprintf("%s must be %v", field, k.Want)
	case *kind.Type:
		out["rule"], out["type"] = "type", k.Want
		why = fmt.Sprintf("%s must be %s, not %s", field, strings.Join(k.Want, " or "), k.Got)
	case *kind.Pattern:
		out["rule"], out["pattern"] = "pattern", k.Want
		why = fmt.Sprintf("%s does not have the allowed form", field)
		if c := nameForm(k.Want); c != nil {
			for key, v := range c {
				out[key] = v
			}
			why = fmt.Sprintf("%s takes only %s, starting with %s, at most %d characters", field, sayList(c["chars"].([]string)), sayList(c["first"].([]string)), c["max"])
		}
	case *kind.MinItems:
		out["rule"], out["min"], out["got"] = "min_items", k.Want, k.Got
		why = fmt.Sprintf("%s needs at least %d entries; it has %d", field, k.Want, k.Got)
	case *kind.MaxItems:
		out["rule"], out["max"], out["got"] = "max_items", k.Want, k.Got
		why = fmt.Sprintf("%s takes at most %d entries; it has %d", field, k.Want, k.Got)
	case *kind.UniqueItems:
		out["rule"] = "unique"
		why = fmt.Sprintf("%s lists the same entry twice", field)
	case *kind.Format:
		out["rule"], out["format"] = "format", k.Want
		why = fmt.Sprintf("%s is not a valid %s", field, k.Want)
	default:
		out["rule"] = "other"
		why = fmt.Sprintf("%s is not allowed here", field)
	}
	if field == "" {
		// The arguments as a whole: no field to point at.
		field = "arguments"
		why = "the arguments" + why
	}
	out["field"] = field
	out["message"] = "Invalid tool arguments: " + why
	return out
}

// firstLeaf is the deepest first cause: the one rule a value broke. Schema
// groups (allOf, a $ref) only hold their causes.
func firstLeaf(ve *jsonschema.ValidationError) *jsonschema.ValidationError {
	for len(ve.Causes) > 0 {
		ve = ve.Causes[0]
	}
	return ve
}

func ratNumber(r *big.Rat) any {
	if r == nil {
		return nil
	}
	if r.IsInt() {
		return r.Num().Int64()
	}
	f, _ := r.Float64()
	return f
}

func joinAny(list []any) string {
	parts := make([]string, len(list))
	for i, v := range list {
		parts[i] = fmt.Sprint(v)
	}
	return strings.Join(parts, ", ")
}

// A name pattern, ^[first][rest]{0,n}$, is most patterns of the contract; it
// is said in words: which characters, which may start it, how long.
var namePattern = regexp.MustCompile(`^\^\[([^\]]+)\]\[([^\]]+)\]\{0,(\d+)\}\$$`)

func nameForm(pattern string) D {
	m := namePattern.FindStringSubmatch(pattern)
	if m == nil {
		return nil
	}
	n := 0
	fmt.Sscan(m[3], &n)
	return D{"chars": charWords(m[2]), "first": charWords(m[1]), "max": n + 1}
}

// charWords says a character class: "a-z0-9-" is lowercase letters, digits
// and -. It is a list, so the console says each part in its own language.
func charWords(class string) []string {
	var words []string
	for _, r := range []struct{ part, word string }{{"a-z", "lowercase letters"}, {"A-Z", "capital letters"}, {"0-9", "digits"}} {
		if strings.Contains(class, r.part) {
			class = strings.Replace(class, r.part, "", 1)
			words = append(words, r.word)
		}
	}
	for _, c := range class {
		words = append(words, string(c))
	}
	return words
}

func sayList(words []string) string {
	if len(words) == 1 {
		return words[0]
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}
