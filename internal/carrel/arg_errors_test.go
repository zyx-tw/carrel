package carrel

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The dialog of #1923 sent a reason of 3 characters and showed only
// "Invalid tool arguments": the answer names the field, the rule and the
// limit, and says it in the message.
func TestATooShortReasonSaysWhichFieldAndWhy(t *testing.T) {
	p, _ := fixture(t)
	r := NewApp(p, nil).Call(context.Background(), "request_create", D{"kind": "quota", "dimension": "vcpu", "amount": 30, "reason": "我就要"}, person("alice", false))
	e := obj(r["error"])
	if e["code"] != "invalid" || e["field"] != "reason" || e["rule"] != "min_length" || num(e["min"]) != 5 || num(e["got"]) != 3 {
		t.Fatalf("error %v", e)
	}
	if e["message"] != "Invalid tool arguments: reason needs at least 5 characters; it has 3" {
		t.Fatalf("message %q", e["message"])
	}
}

// Every argument any tool refuses gets a field and a reason: no form of the
// console, built from these schemas or by hand, can show the bare
// "Invalid tool arguments" again (#1923).
func TestEveryRefusedArgumentSaysWhichFieldAndWhy(t *testing.T) {
	compiler := jsonschema.NewCompiler()
	checked := 0
	for _, d := range dicts(Contract["tools"]) {
		name := str(d["name"])
		must(compiler.AddResource("https://carrel.invalid/schema/"+name, d["inputSchema"]))
		schema, err := compiler.Compile("https://carrel.invalid/schema/" + name)
		must(err)
		props := obj(obj(d["inputSchema"])["properties"])
		for prop, s := range props {
			for rule, bad := range badValues(obj(s)) {
				err := schema.Validate(map[string]any{prop: bad})
				if err == nil {
					continue
				}
				e := invalidArguments(err)
				checked++
				if e["field"] == nil || e["rule"] == nil || e["message"] == "Invalid tool arguments" || !strings.HasPrefix(str(e["message"]), "Invalid tool arguments: ") {
					t.Errorf("%s %s (%s): %v", name, prop, rule, e)
				}
			}
		}
		// An argument the tool does not have is named too.
		if e := invalidArguments(schema.Validate(map[string]any{"no_such_argument": 1})); e["field"] == nil {
			t.Errorf("%s: unknown argument %v", name, e)
		}
	}
	if checked < 500 {
		t.Fatalf("only %d refusals checked", checked)
	}
}

// badValues are values that break each rule of one property's schema.
func badValues(s D) map[string]any {
	out := map[string]any{"type": []any{map[string]any{"x": 1}}}
	if n, ok := s["minLength"]; ok && num(n) > 0 {
		out["minLength"] = strings.Repeat("a", int(num(n))-1)
	}
	if n, ok := s["maxLength"]; ok {
		out["maxLength"] = strings.Repeat("a", int(num(n))+1)
	}
	if n, ok := s["minimum"]; ok {
		out["minimum"] = num(n) - 1
	}
	if n, ok := s["maximum"]; ok {
		out["maximum"] = num(n) + 1
	}
	if _, ok := s["enum"]; ok {
		out["enum"] = "not-a-choice"
	}
	if _, ok := s["pattern"]; ok {
		out["pattern"] = "!"
	}
	if n, ok := s["maxItems"]; ok {
		list := make([]any, int(num(n))+1)
		for i := range list {
			list[i] = i
		}
		out["maxItems"] = list
	}
	return out
}

// The name patterns are said in words.
func TestANamePatternIsSaidInWords(t *testing.T) {
	c := nameForm("^[a-z][a-z0-9-]{0,31}$")
	if sayList(c["chars"].([]string)) != "lowercase letters, digits and -" || sayList(c["first"].([]string)) != "lowercase letters" || num(c["max"]) != 32 {
		t.Fatalf("%v", c)
	}
	if nameForm("^https?://") != nil {
		t.Fatal("a pattern that is not a name was said as one")
	}
}

// No page writes a failure as a bare message with its id glued on: tell puts
// why next to the field and the id on a small line of its own (#1923).
func TestNoPageGluesTheErrorIDToTheMessage(t *testing.T) {
	glued := regexp.MustCompile(`Error ID \$\{|\.textContent = (err|e)\.message`)
	for _, name := range []string{"web/app.js", "web/console.js"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if glued.MatchString(line) {
				t.Errorf("%s:%d: show a failure with tell or idLine: %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// A call that names tenant: undefined keeps call() from adding the project of
// the address, and works on the person's own tenant instead (#1923: the quota
// dialog on /r/requests?tenant=<project>). Name a tenant only when there is one.
func TestNoPageNamesAnUndefinedTenant(t *testing.T) {
	loose := regexp.MustCompile(`tenant: [A-Za-z_.]*\?\.slug`)
	for _, name := range []string{"web/app.js", "web/console.js"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			if loose.MatchString(line) {
				t.Errorf("%s:%d: %s", name, i+1, strings.TrimSpace(line))
			}
		}
	}
}
