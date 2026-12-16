package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// web outlives the longest wait a tool takes, 55 seconds. It follows no
// redirect: a site answers at its own address, and a token goes nowhere else.
var web = &http.Client{Timeout: 100 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// tool is one entry of GET /v1/tools.
type tool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema schema `json:"inputSchema"`
	Output      *struct {
		List    string   `json:"list"`
		Columns []string `json:"columns"`
	} `json:"output,omitempty"`
	Plugin bool `json:"plugin,omitempty"`
}

type schema struct {
	Type        any               `json:"type,omitempty"`
	Description string            `json:"description,omitempty"`
	Enum        []any             `json:"enum,omitempty"`
	Default     any               `json:"default,omitempty"`
	Items       *schema           `json:"items,omitempty"`
	Properties  map[string]schema `json:"properties,omitempty"`
	Required    []string          `json:"required,omitempty"`
}

type client struct{ site *site }

// token is a working access token, renewed when it is about to end or when
// the site refused it (spent).
func (c *client) token(spent string) (string, error) {
	if c.site.Access != spent && time.Until(c.site.Expires) > 30*time.Second {
		return c.site.Access, nil
	}
	unlock, err := lockSite(c.site.Origin)
	if err != nil {
		return "", err
	}
	defer unlock()
	// Another carrelctl may have renewed it meanwhile.
	s, err := loadSite(c.site.Origin)
	if err != nil {
		return "", err
	}
	c.site = s
	if s.Access != spent && time.Until(s.Expires) > 30*time.Second {
		return s.Access, nil
	}
	again := usagef("your sign-in to %s ended. Run: carrelctl login %s", s.Origin, s.Origin)
	if s.Refresh == "" {
		return "", again
	}
	var t tokens
	err = postOAuth(s.Origin+"/oauth/token", "application/x-www-form-urlencoded",
		url.Values{"grant_type": {"refresh_token"}, "client_id": {s.ClientID}, "refresh_token": {s.Refresh}}.Encode(), &t)
	var refused oauthRefusal
	if errors.As(err, &refused) {
		return "", again
	}
	if err != nil {
		return "", err
	}
	t.into(s)
	return s.Access, s.save()
}

// send makes one request with the token, and once more with a new token when
// the site no longer takes this one.
func (c *client) send(method, path string, body []byte) (int, []byte, error) {
	spent := ""
	for {
		token, err := c.token(spent)
		if err != nil {
			return 0, nil, err
		}
		r, err := http.NewRequest(method, c.site.Origin+path, bytes.NewReader(body))
		if err != nil {
			return 0, nil, err
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("User-Agent", "carrelctl/"+version)
		response, err := web.Do(r)
		if err != nil {
			return 0, nil, usagef("%s does not answer: %v", c.site.Origin, err)
		}
		answer, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			return 0, nil, usagef("%s stopped answering: %v", c.site.Origin, err)
		}
		if response.StatusCode == 401 && spent == "" {
			spent = token
			continue
		}
		return response.StatusCode, answer, nil
	}
}

// call runs a tool and returns its result, a refusal included.
func (c *client) call(name string, args map[string]any) (map[string]any, error) {
	body, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	status, answer, err := c.send("POST", "/v1/tools/"+url.PathEscape(name), body)
	if err != nil {
		return nil, err
	}
	result := map[string]any{}
	numbers := json.NewDecoder(bytes.NewReader(answer))
	numbers.UseNumber()
	if numbers.Decode(&result) != nil || result["ok"] == nil {
		return nil, usagef("%s answered %d and no result", c.site.Origin, status)
	}
	return result, nil
}

// run calls a tool and waits for the work it starts, unless the caller said
// how long to wait.
func (c *client) run(t tool, args map[string]any, progress io.Writer) (map[string]any, error) {
	_, takesKey := t.InputSchema.Properties["idempotency_key"]
	if takesKey && args["idempotency_key"] == nil {
		args["idempotency_key"] = "carrelctl-" + randomText()
	}
	result, err := c.call(t.Name, args)
	if err != nil && takesKey {
		// The answer was lost, not always the call: the same key cannot run
		// the work twice.
		time.Sleep(time.Second)
		if result, err = c.call(t.Name, args); err != nil {
			return nil, usagef("%v\nThe work may have started. This runs it once only: add --idempotency_key %v to the same command", err, args["idempotency_key"])
		}
	}
	if err != nil {
		return nil, err
	}
	if _, chose := args["wait_seconds"]; chose || t.Name == "operation_get" {
		return result, nil
	}
	phase := ""
	for {
		op, _ := result["operation"].(map[string]any)
		if op == nil || op["id"] == nil || result["ok"] != true || finished(op) {
			return result, nil
		}
		if now := strings.TrimSpace(fmt.Sprint(op["state"], " ", text(op["phase"]))); now != phase {
			phase = now
			fmt.Fprintf(progress, "%s: %s. Ctrl-C stops the waiting, not the work: carrelctl operation_get --operation_id %s\n", clean(t.Name), clean(now), clean(text(op["id"])))
		}
		ask := map[string]any{"operation_id": op["id"], "wait_seconds": 25}
		if args["tenant"] != nil {
			ask["tenant"] = args["tenant"]
		}
		next, err := c.call("operation_get", ask)
		if err != nil {
			return nil, err
		}
		// operation_get answers with a list of the one operation, the tool
		// that started it with the operation itself.
		ops, _ := next["operations"].([]any)
		if next["ok"] == true {
			if len(ops) != 1 {
				return nil, usagef("%s does not know operation %s any more", c.site.Origin, text(op["id"]))
			}
			next["operation"] = ops[0]
			delete(next, "operations")
		}
		result = next
	}
}

func finished(op map[string]any) bool {
	switch op["state"] {
	case "succeeded", "failed", "rolled_back", "cleanup_failed":
		return true
	}
	return op["done"] == true
}

// failure is the error of a refused call or of work that did not succeed.
func failure(result map[string]any) map[string]any {
	op, _ := result["operation"].(map[string]any)
	if result["ok"] == true && (op == nil || !finished(op) || op["state"] == "succeeded") {
		return nil
	}
	from := result
	if result["ok"] == true {
		from = op
	}
	e, _ := from["error"].(map[string]any)
	out := map[string]any{"message": "It failed", "code": text(from["state"])}
	for k, v := range e {
		out[k] = v
	}
	if op != nil {
		out["operation_id"] = op["id"]
	}
	return out
}

// tools is what the signed-in account may run. It is kept in a file, so a
// command needs no extra request and the shell completion needs none at all.
func (c *client) tools(fresh bool) ([]tool, error) {
	path, err := siteFile(c.site.Origin, ".tools.json")
	if err != nil {
		return nil, err
	}
	var kept []tool
	if info, err := os.Stat(path); !fresh && err == nil && time.Since(info.ModTime()) < 24*time.Hour && readJSON(path, &kept) == nil && len(kept) > 0 {
		return kept, nil
	}
	status, answer, err := c.send("GET", "/v1/tools", nil)
	if err != nil {
		return nil, err
	}
	var list struct {
		Tools []tool `json:"tools"`
	}
	if status != 200 || json.Unmarshal(answer, &list) != nil || len(list.Tools) == 0 {
		return nil, usagef("%s answered %d and no tools", c.site.Origin, status)
	}
	return list.Tools, writePrivate(path, list.Tools)
}

func (c *client) forgetTools() {
	if path, err := siteFile(c.site.Origin, ".tools.json"); err == nil {
		_ = os.Remove(path)
	}
}

func (c *client) tool(name string) (tool, error) {
	kept, err := c.tools(false)
	if err != nil {
		return tool{}, err
	}
	for _, t := range kept {
		if t.Name == name {
			return t, nil
		}
	}
	return c.freshTool(name)
}

func (c *client) freshTool(name string) (tool, error) {
	all, err := c.tools(true)
	if err != nil {
		return tool{}, err
	}
	for _, t := range all {
		if t.Name == name {
			return t, nil
		}
	}
	return tool{}, usagef("you have no tool %q on %s. See carrelctl tools", name, c.site.Origin)
}

// logout ends the sign-in on the site too, then forgets it here.
func (c *client) logout(out io.Writer) error {
	var ended error
	if c.site.Refresh != "" {
		ended = postOAuth(c.site.Origin+"/oauth/revoke", "application/x-www-form-urlencoded",
			url.Values{"client_id": {c.site.ClientID}, "token": {c.site.Refresh}, "token_type_hint": {"refresh_token"}}.Encode(), &struct{}{})
	}
	c.forgetTools()
	path, err := siteFile(c.site.Origin, ".site.json")
	if err == nil {
		err = os.Remove(path)
	}
	if chosenSite() == c.site.Origin {
		if chosen, e := chosenFile(); e == nil {
			_ = os.Remove(chosen)
		}
	}
	if err != nil {
		return err
	}
	if ended != nil {
		return fmt.Errorf("signed out here, but the site did not confirm it: %w", ended)
	}
	fmt.Fprintf(out, "Signed out of %s.\n", c.site.Origin)
	return nil
}
