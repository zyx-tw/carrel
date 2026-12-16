package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// kinds are the JSON types an argument takes: its type, or its enum's.
func (s schema) kinds() []string {
	switch t := s.Type.(type) {
	case string:
		return []string{t}
	case []any:
		out := []string{}
		for _, v := range t {
			if v != "null" {
				out = append(out, fmt.Sprint(v))
			}
		}
		return out
	}
	if len(s.Enum) > 0 {
		for _, v := range s.Enum {
			if _, ok := v.(string); !ok {
				return nil
			}
		}
		return []string{"string"}
	}
	return nil
}

func (s schema) is(kind string) bool { return slices.Contains(s.kinds(), kind) }

// property finds an argument by its flag: --memory_mb or --memory-mb.
func (t tool) property(flag string) (string, schema, bool) {
	for _, name := range []string{flag, strings.ReplaceAll(flag, "-", "_")} {
		if p, ok := t.InputSchema.Properties[name]; ok {
			return name, p, true
		}
	}
	return "", schema{}, false
}

// parseArgs reads a tool's arguments: one JSON object, flags, or both, where
// a flag wins. A flag given again adds to a list.
func parseArgs(t tool, args []string) (map[string]any, bool, error) {
	values, asJSON, fromFlag := map[string]any{}, false, map[string]bool{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--json" {
			asJSON = true
			continue
		}
		if strings.HasPrefix(a, "{") {
			object := map[string]any{}
			d := json.NewDecoder(strings.NewReader(a))
			d.UseNumber()
			if err := d.Decode(&object); err != nil || d.More() {
				return nil, asJSON, fmt.Errorf("the arguments are not one JSON object: %s", a)
			}
			for k, v := range object {
				if !fromFlag[k] {
					values[k] = v
				}
			}
			continue
		}
		if !strings.HasPrefix(a, "--") {
			return nil, asJSON, fmt.Errorf("%q has no argument name before it. See carrelctl %s --help", a, t.Name)
		}
		flag, value, joined := strings.Cut(a[2:], "=")
		name, p, ok := t.property(flag)
		if !ok {
			return nil, asJSON, fmt.Errorf("%s has no argument --%s. See carrelctl %s --help", t.Name, flag, t.Name)
		}
		if !joined {
			next := i+1 < len(args) && !strings.HasPrefix(args[i+1], "--")
			switch {
			case p.is("boolean") && !(next && (args[i+1] == "true" || args[i+1] == "false")):
				value = "true"
			case next:
				i++
				value = args[i]
			default:
				return nil, asJSON, fmt.Errorf("--%s needs a value", flag)
			}
		}
		v, err := p.parse(value)
		if err != nil {
			return nil, asJSON, fmt.Errorf("--%s: %w", flag, err)
		}
		if list, ok := v.([]any); ok && fromFlag[name] {
			if before, ok := values[name].([]any); ok {
				v = append(before, list...)
			}
		}
		values[name], fromFlag[name] = v, true
	}
	for _, name := range t.InputSchema.Required {
		if values[name] == nil {
			return nil, asJSON, fmt.Errorf("%s needs --%s. See carrelctl %s --help", t.Name, name, t.Name)
		}
	}
	return values, asJSON, nil
}

func parseJSON(text string) (any, error) {
	var v any
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	if err := d.Decode(&v); err != nil || d.More() {
		return nil, fmt.Errorf("%q is not JSON", text)
	}
	return v, nil
}

// parse reads a flag's text as the argument's type. The site checks the rest.
func (s schema) parse(text string) (any, error) {
	switch {
	case s.is("array"):
		if strings.HasPrefix(text, "[") {
			v, err := parseJSON(text)
			if list, ok := v.([]any); ok && err == nil {
				return list, nil
			}
			return nil, fmt.Errorf("%q is not a JSON list", text)
		}
		item := schema{Type: "string"}
		if s.Items != nil && len(s.Items.kinds()) > 0 {
			item = *s.Items
		}
		v, err := item.parse(text)
		return []any{v}, err
	case s.is("object"):
		v, err := parseJSON(text)
		if _, ok := v.(map[string]any); !ok || err != nil {
			return nil, fmt.Errorf("%q is not a JSON object", text)
		}
		return v, nil
	case s.is("boolean"):
		v, err := strconv.ParseBool(text)
		if err != nil {
			return nil, fmt.Errorf("%q is not true or false", text)
		}
		return v, nil
	case (s.is("integer") || s.is("number")) && !s.is("string"):
		if _, err := strconv.ParseFloat(text, 64); err != nil {
			return nil, fmt.Errorf("%q is not a number", text)
		}
		v, err := parseJSON(text)
		if err != nil {
			return nil, fmt.Errorf("%q is not a number", text)
		}
		return v, nil
	case s.is("string"):
		return text, nil
	}
	// Several shapes, such as machine_create's image: a name or an object.
	if strings.HasPrefix(text, "{") || strings.HasPrefix(text, "[") {
		return parseJSON(text)
	}
	return text, nil
}

// label is what a flag's value is, for --help.
func (s schema) label() string {
	if len(s.Enum) > 0 {
		out := []string{}
		for _, v := range s.Enum {
			out = append(out, fmt.Sprint(v))
		}
		return strings.Join(out, "|")
	}
	switch {
	case s.is("array"):
		if s.Items != nil && (s.Items.is("object") || s.Items.is("array")) {
			return "JSON, repeat for more"
		}
		return "text, repeat for more"
	case s.is("object"):
		return "JSON"
	case s.is("boolean"):
		return ""
	case s.is("integer"), s.is("number"):
		return "number"
	case s.is("string"):
		return "text"
	}
	return "text or JSON"
}

func toolHelp(out io.Writer, t tool) error {
	fmt.Fprintf(out, "%s\n\ncarrelctl %s", clean(t.Description), clean(t.Name))
	for _, name := range t.InputSchema.Required {
		fmt.Fprintf(out, " --%s <%s>", clean(name), clean(t.InputSchema.Properties[name].label()))
	}
	fmt.Fprintln(out)
	names := []string{}
	for name := range t.InputSchema.Properties {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		a, b := slices.Contains(t.InputSchema.Required, names[i]), slices.Contains(t.InputSchema.Required, names[j])
		if a != b {
			return a
		}
		return names[i] < names[j]
	})
	for _, name := range names {
		p := t.InputSchema.Properties[name]
		fmt.Fprintf(out, "\n  --%s", clean(name))
		if label := p.label(); label != "" {
			fmt.Fprintf(out, " <%s>", clean(label))
		}
		if slices.Contains(t.InputSchema.Required, name) {
			fmt.Fprint(out, "  required")
		}
		fmt.Fprintln(out)
		if p.Description != "" {
			fmt.Fprintln(out, "     ", clean(p.Description))
		}
	}
	return nil
}
