package main

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// clean drops control characters, so a name or a note someone else wrote
// cannot move the cursor or change the terminal.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
}

func text(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return map[bool]string{true: "yes", false: "no"}[v]
	case []any:
		parts := []string{}
		for _, item := range v {
			parts = append(parts, text(item))
		}
		return strings.Join(parts, ", ")
	case map[string]any:
		keys := sortedKeys(v)
		parts := []string{}
		for _, k := range keys {
			parts = append(parts, k+"="+text(v[k]))
		}
		return strings.Join(parts, " ")
	}
	return fmt.Sprint(v)
}

// field is a value as text; a field named *_at or at holds a Unix time.
func field(name string, v any) string {
	if n, ok := v.(json.Number); ok && (name == "at" || strings.HasSuffix(name, "_at")) {
		if seconds, err := n.Float64(); err == nil && seconds > 1e9 {
			return time.Unix(int64(seconds), 0).Format("2006-01-02 15:04")
		}
	}
	return text(v)
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// What names a thing comes first.
	first := []string{"name", "id", "slug", "state", "status"}
	rank := func(k string) int {
		if i := slices.Index(first, k); i >= 0 {
			return i
		}
		return len(first)
	}
	sort.Slice(keys, func(i, j int) bool {
		if a, b := rank(keys[i]), rank(keys[j]); a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})
	return keys
}

// render prints a result for people: its list as a table, then every other
// field, as a one-time secret may be among them.
func render(out io.Writer, t tool, result map[string]any) {
	rest := map[string]any{}
	for k, v := range result {
		if k != "ok" && v != nil {
			rest[k] = v
		}
	}
	// Finished work: its result is what the caller asked for.
	if op, ok := rest["operation"].(map[string]any); ok && op["state"] == "succeeded" && t.Name != "operation_get" {
		delete(rest, "operation")
		if done, ok := op["result"].(map[string]any); ok {
			for k, v := range done {
				if _, taken := rest[k]; !taken && k != "ok" && v != nil {
					rest[k] = v
				}
			}
		}
	}
	printed := false
	name, columns := listOf(t, rest)
	if list, ok := rest[name].([]any); ok {
		delete(rest, name)
		printed = true
		if len(list) == 0 {
			fmt.Fprintf(out, "No %s.\n", clean(strings.ReplaceAll(name, "_", " ")))
		} else {
			objects(out, list, columns)
		}
	}
	if len(rest) > 0 {
		if printed {
			fmt.Fprintln(out)
		}
		show(out, rest, "")
	} else if !printed {
		fmt.Fprintln(out, "Done.")
	}
}

// listOf is the list in a tool's result and its columns: as the tool says, or,
// for a site or a plugin from before tools said so, the one list of objects a
// *_list tool answers with and the plain fields of its rows.
func listOf(t tool, result map[string]any) (string, []string) {
	if t.Output != nil {
		return t.Output.List, t.Output.Columns
	}
	if !strings.HasSuffix(t.Name, "_list") && !strings.HasSuffix(t.Name, "-list") {
		return "", nil
	}
	found, fields := "", map[string]any{}
	for name, v := range result {
		list, ok := v.([]any)
		if !ok {
			continue
		}
		if found != "" {
			return "", nil
		}
		found = name
		for _, item := range list {
			row, ok := item.(map[string]any)
			if !ok {
				return "", nil
			}
			for k, v := range row {
				switch v.(type) {
				case map[string]any, []any, nil:
				default:
					fields[k] = v
				}
			}
		}
	}
	return found, sortedKeys(fields)
}

// objects prints rows with the columns some row has.
func objects(out io.Writer, list []any, columns []string) {
	head, rows := []string{}, make([][]string, len(list))
	for _, c := range columns {
		cells, some := make([]string, len(list)), false
		for i, item := range list {
			row, _ := item.(map[string]any)
			cells[i] = field(c, row[c])
			some = some || cells[i] != ""
		}
		if some {
			head = append(head, strings.ToUpper(strings.ReplaceAll(c, "_", " ")))
			for i := range rows {
				rows[i] = append(rows[i], cells[i])
			}
		}
	}
	if len(head) == 0 { // the rows have other fields than the tool said
		show(out, map[string]any{"rows": list}, "")
		return
	}
	table(out, head, rows)
}

// wide says whether a terminal draws r two columns wide.
func wide(r rune) bool {
	return r >= 0x1100 && (r <= 0x115f || r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7a3 || r >= 0xf900 && r <= 0xfaff ||
		r >= 0xfe30 && r <= 0xfe6f || r >= 0xff00 && r <= 0xff60 || r >= 0xffe0 && r <= 0xffe6 || r >= 0x1f300 && r <= 0x1faff || r >= 0x20000 && r <= 0x3fffd)
}

func width(s string) int {
	n := 0
	for _, r := range s {
		n++
		if wide(r) {
			n++
		}
	}
	return n
}

func table(out io.Writer, head []string, rows [][]string) {
	all := rows
	if head != nil {
		all = append([][]string{head}, rows...)
	}
	widths := []int{}
	for _, row := range all {
		for i := range row {
			row[i] = strings.Join(strings.Fields(clean(row[i])), " ")
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], width(row[i]))
		}
	}
	for _, row := range all {
		var b strings.Builder
		for i, cell := range row {
			b.WriteString(cell)
			if i < len(row)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-width(cell)+2))
			}
		}
		fmt.Fprintln(out, strings.TrimRight(b.String(), " "))
	}
}

// show prints an object as indented "name: value" lines.
func show(out io.Writer, m map[string]any, indent string) {
	for _, k := range sortedKeys(m) {
		name := clean(k)
		switch v := m[k].(type) {
		case nil:
		case map[string]any:
			if len(v) == 0 {
				fmt.Fprintf(out, "%s%s: none\n", indent, name)
				continue
			}
			fmt.Fprintf(out, "%s%s:\n", indent, name)
			show(out, v, indent+"  ")
		case []any:
			if len(v) == 0 {
				fmt.Fprintf(out, "%s%s: none\n", indent, name)
				continue
			}
			if _, nested := v[0].(map[string]any); !nested {
				fmt.Fprintf(out, "%s%s: %s\n", indent, name, clean(text(v)))
				continue
			}
			fmt.Fprintf(out, "%s%s:\n", indent, name)
			for _, item := range v {
				row, ok := item.(map[string]any)
				if !ok {
					row = map[string]any{"value": item}
				}
				var b strings.Builder
				show(&b, row, indent+"    ")
				fmt.Fprintf(out, "%s  - %s", indent, strings.TrimPrefix(b.String(), indent+"    "))
			}
		default:
			value := clean(field(k, v))
			if strings.Contains(value, "\n") {
				value = "\n" + indent + "  " + strings.ReplaceAll(strings.TrimRight(value, "\n"), "\n", "\n"+indent+"  ")
			}
			fmt.Fprintf(out, "%s%s: %s\n", indent, name, value)
		}
	}
}

// printFailure prints why a call failed and what to do, with the error id the
// site's admin can look up.
func printFailure(out io.Writer, e map[string]any) {
	fmt.Fprintf(out, "carrelctl: %s (%s)\n", clean(text(e["message"])), clean(text(e["code"])))
	rest := map[string]any{}
	for k, v := range e {
		if k != "message" && k != "code" {
			rest[k] = v
		}
	}
	show(out, rest, "  ")
}

func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}
