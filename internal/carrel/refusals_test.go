package carrel

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// A machine that would go over the tenant's vCPU says so with the field to
// lower, the template and its parts, so the console says it in Chinese next
// to CPU (#1946).
func TestAQuotaRefusalNamesTheFieldAndItsParts(t *testing.T) {
	p, _ := fixture(t)
	r := NewApp(p, nil).Call(context.Background(), "machine_create", D{"name": "big", "cpu": 64, "dry_run": true}, person("alice", false))
	e := obj(r["error"])
	if e["code"] != "quota_exceeded" || e["field"] != "cpu" || e["dimension"] != "vcpu" || e["template"] == nil {
		t.Fatalf("error %v", e)
	}
	params := obj(e["params"])
	if params["dimension"] != "vcpu" || num(params["used"]) != 64 || num(params["limit"]) != 16 {
		t.Fatalf("params %v", params)
	}
	if e["message"] != "Tenant quota would be exceeded: vcpu would be 64, the limit is 16" {
		t.Fatalf("message %q", e["message"])
	}
}

// A name a machine already has is refused at the name field.
func TestATakenNameIsRefusedAtTheNameField(t *testing.T) {
	p, _ := fixture(t)
	seedMachine(p, "web", 10100)
	e := failure(member(p, "machine_create", D{"name": "web", "dry_run": true}))
	if e["code"] != "conflict" || e["field"] != "name" || e["message"] != "Machine name is already allocated" {
		t.Fatalf("error %v", e)
	}
}

// Every pattern of the contract is said in words: what it takes, not only
// that the form is wrong (#1946).
func TestEveryPatternIsSaidInWords(t *testing.T) {
	seen := 0
	for pattern, field := range contractPatterns() {
		seen++
		if describePattern(pattern, field, D{}) == "" {
			t.Errorf("%s: %q has no words: add it to patternForms", field, pattern)
		}
	}
	if seen < 30 {
		t.Fatalf("only %d patterns", seen)
	}
	out := D{}
	if why := describePattern(`^(all|(tcp|udp)/[0-9]{1,5})$`, "ports.0", out); why != "ports.0 takes all, or a protocol and a port, such as tcp/443" || out["form"] != "ports" {
		t.Fatalf("%q %v", why, out)
	}
	if why := describePattern(`^ins_[0-9a-f]{16}$`, "install_id", D{}); why != "install_id takes ins_ and 16 hex digits (0-9, a-f)" {
		t.Fatalf("%q", why)
	}
}

// contractPatterns is every pattern of a tool argument, with one field that
// has it.
func contractPatterns() map[string]string {
	out := map[string]string{}
	var walk func(D)
	walk = func(props D) {
		for name, v := range props {
			s := obj(v)
			if p := str(s["pattern"]); p != "" {
				out[p] = name
			}
			walk(obj(s["properties"]))
			if items := obj(s["items"]); items != nil {
				if p := str(items["pattern"]); p != "" {
					out[p] = name
				}
				walk(obj(items["properties"]))
			}
		}
	}
	for _, d := range dicts(Contract["tools"]) {
		walk(obj(obj(d["inputSchema"])["properties"]))
	}
	return out
}

// The label a form gives an argument is the one a refusal names, and a
// zh-TW page says it in Chinese: no "Request id" on a Chinese page (#1946).
// label is i18n.js's: words, then the name with its acronyms in capitals.
func TestEveryArgumentLabelIsInTheChineseTable(t *testing.T) {
	src, err := os.ReadFile("web/i18n.js")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`const words = \{(.*)\};`).FindSubmatch(src)
	if line == nil {
		t.Fatal("i18n.js has no words")
	}
	words := map[string]string{}
	for _, m := range regexp.MustCompile(`(\w+): "([^"]*)"`).FindAllStringSubmatch(string(line[1]), -1) {
		words[m[1]] = m[2]
	}
	acr := regexp.MustCompile(`const acronyms = /\\b\(([a-z0-9|]+)\)\\b/gi;`).FindSubmatch(src)
	if acr == nil {
		t.Fatal("i18n.js has no acronyms")
	}
	acronyms := regexp.MustCompile(`(?i)\b(` + string(acr[1]) + `)\b`)
	cased := map[string]string{"ips": "IPs", "vcpu": "vCPU", "ipv6": "IPv6"}
	label := func(name string) string {
		if w, ok := words[name]; ok {
			return w
		}
		s := strings.ToUpper(name[:1]) + strings.ReplaceAll(name[1:], "_", " ")
		s = acronyms.ReplaceAllStringFunc(s, func(w string) string {
			if c, ok := cased[strings.ToLower(w)]; ok {
				return c
			}
			return strings.ToUpper(w)
		})
		return regexp.MustCompile(` mb$`).ReplaceAllString(regexp.MustCompile(` gb$`).ReplaceAllString(s, " (GiB)"), " (MiB)")
	}
	if label("request_id") != "Request ID" || label("memory_mb") != "Memory (MiB)" || label("proto") != "Protocol" {
		t.Fatalf("label is not i18n.js's: %q %q %q", label("request_id"), label("memory_mb"), label("proto"))
	}
	var walk func(D)
	missing := map[string]string{}
	walk = func(props D) {
		for name, v := range props {
			if _, ok := zhTW[label(name)]; !ok {
				missing[label(name)] = name
			}
			s := obj(v)
			walk(obj(s["properties"]))
			walk(obj(obj(s["items"])["properties"]))
		}
	}
	for _, d := range dicts(Contract["tools"]) {
		walk(obj(obj(d["inputSchema"])["properties"]))
	}
	for l, name := range missing {
		t.Errorf("%s: label %q has no zh-TW entry", name, l)
	}
}

// A refusal a person meets in the console is in the table: every
// failSaying template, every pattern's words, and each fail() that is about a field,
// that something is not found or that a quota is full (#1946).
func TestRefusalsAreInTheChineseTable(t *testing.T) {
	for _, f := range patternForms {
		if _, ok := zhTW[f.say]; !ok {
			t.Errorf("pattern words %q have no zh-TW entry", f.say)
		}
	}
	for _, say := range []string{"{field} takes {n} hex digits (0-9, a-f)", "{field} takes {prefix} and {n} hex digits (0-9, a-f)"} {
		if _, ok := zhTW[say]; !ok {
			t.Errorf("%q has no zh-TW entry", say)
		}
	}
	files, _ := filepath.Glob("*.go")
	fs := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fs, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, ok := c.Fun.(*ast.Ident)
			if !ok {
				return true
			}
			text := func(i int) string {
				if i >= len(c.Args) {
					return ""
				}
				l, ok := c.Args[i].(*ast.BasicLit)
				if !ok || l.Kind != token.STRING {
					return ""
				}
				s, _ := strconv.Unquote(l.Value)
				return s
			}
			var say string
			switch id.Name {
			case "failSaying":
				if say = text(2); say == "" {
					t.Errorf("%s: failSaying takes its sentence as a literal", fs.Position(c.Pos()))
				}
			case "fail":
				code, field := text(0), false
				for _, d := range c.Args[2:] {
					ast.Inspect(d, func(n ast.Node) bool {
						if l, ok := n.(*ast.BasicLit); ok && l.Value == `"field"` {
							field = true
						}
						return true
					})
				}
				if field || code == "not_found" || code == "quota_exceeded" {
					if say = text(1); say == "" {
						t.Errorf("%s: a %s refusal a person reads is a literal or a failSaying template", fs.Position(c.Pos()), code)
					}
				}
			}
			if _, ok := zhTW[say]; say != "" && !ok && zhTW[say+"."] == "" {
				t.Errorf("%s: %q has no zh-TW entry", fs.Position(c.Pos()), say)
			}
			return true
		})
	}
}
