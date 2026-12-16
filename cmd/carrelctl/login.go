package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// loginWait is how long login waits for the browser.
const loginWait = 10 * time.Minute

// openBrowser is replaced in tests.
var openBrowser = func(address string) {
	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", address).Start()
	case "windows":
		_ = exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Start()
	default:
		_ = exec.Command("xdg-open", address).Start()
	}
}

func randomText() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// login signs in as an MCP client does: it registers itself with a loopback
// address, opens the site's sign-in page and takes the code that comes back,
// from the browser on this computer or pasted from one elsewhere.
func login(args []string, out, errOut io.Writer) error {
	browser := true
	address := ""
	for _, a := range args {
		switch {
		case a == "--no-browser":
			browser = false
		case strings.HasPrefix(a, "-") || address != "":
			return usagef("usage: carrelctl login <https://your-site> [--no-browser]")
		default:
			address = a
		}
	}
	if address == "" {
		if address = chosenSite(); address == "" {
			return usagef("usage: carrelctl login <https://your-site> [--no-browser]")
		}
	}
	origin, err := siteOrigin(address)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	redirect := fmt.Sprintf("http://%s/callback", listener.Addr())

	registration, _ := json.Marshal(map[string]any{"client_name": "carrelctl", "redirect_uris": []string{redirect}, "token_endpoint_auth_method": "none"})
	var registered struct {
		ClientID string `json:"client_id"`
	}
	if err := postOAuth(origin+"/oauth/register", "application/json", string(registration), &registered); err != nil {
		return err
	}
	state, verifier := randomText(), randomText()
	sum := sha256.Sum256([]byte(verifier))
	signIn := origin + "/oauth/authorize?" + url.Values{"response_type": {"code"}, "client_id": {registered.ClientID}, "redirect_uri": {redirect},
		"state": {state}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "resource": {origin + "/mcp"}}.Encode()

	answers := make(chan url.Values, 2)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" || r.URL.Query().Get("state") != state {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintln(w, "You can close this page and go back to the terminal.")
		select {
		case answers <- r.URL.Query():
		default:
		}
	})}
	go func() { _ = server.Serve(listener) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.Shutdown(ctx)
	}()

	fmt.Fprintf(errOut, "Sign in on this page:\n\n%s\n\n", signIn)
	if browser {
		openBrowser(signIn)
	}
	fmt.Fprintln(errOut, "On another computer, the last page does not load: copy its address and paste it here.")
	go pasted(os.Stdin, state, answers, errOut)

	select {
	case answer := <-answers:
		if answer.Get("code") == "" {
			return fmt.Errorf("the site did not sign you in: %s", answer.Get("error"))
		}
		var t tokens
		form := url.Values{"grant_type": {"authorization_code"}, "client_id": {registered.ClientID}, "code": {answer.Get("code")}, "code_verifier": {verifier}, "redirect_uri": {redirect}}
		if err := postOAuth(origin+"/oauth/token", "application/x-www-form-urlencoded", form.Encode(), &t); err != nil {
			return err
		}
		s := &site{Origin: origin, ClientID: registered.ClientID}
		t.into(s)
		if err := errors.Join(s.save(), chooseSite(origin)); err != nil {
			return err
		}
	case <-time.After(loginWait):
		return errors.New("nobody signed in within 10 minutes. Run the command again")
	}
	s, err := loadSite(origin)
	if err != nil {
		return err
	}
	c := &client{site: s}
	c.forgetTools()
	result, err := c.call("whoami", map[string]any{})
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Signed in to %s as %s.\n", origin, clean(fmt.Sprint(result["username"])))
	return nil
}

// pasted reads the address of the last page, which holds the code. The end of
// the input means nobody pastes: the browser may still answer.
func pasted(in io.Reader, state string, answers chan<- url.Values, errOut io.Writer) {
	lines := bufio.NewScanner(in)
	for lines.Scan() {
		text := strings.TrimSpace(lines.Text())
		if text == "" {
			continue
		}
		u, err := url.Parse(text)
		if err != nil || u.Query().Get("state") != state {
			fmt.Fprintln(errOut, "That is not the address of the last page of this sign-in. Paste all of it.")
			continue
		}
		answers <- u.Query()
		return
	}
}

type tokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	Seconds int    `json:"expires_in"`
}

func (t tokens) into(s *site) {
	s.Access = t.Access
	if t.Refresh != "" {
		s.Refresh = t.Refresh
	}
	if t.Seconds <= 0 {
		t.Seconds = 60
	}
	s.Expires = time.Now().Add(time.Duration(t.Seconds) * time.Second)
}

// oauthRefusal is the code of an OAuth error, such as invalid_grant.
type oauthRefusal string

func (e oauthRefusal) Error() string { return "the site refused the sign-in: " + string(e) }

func postOAuth(address, kind, body string, into any) error {
	r, err := http.NewRequest("POST", address, strings.NewReader(body))
	if err != nil {
		return usageError{err}
	}
	r.Header.Set("Content-Type", kind)
	response, err := web.Do(r)
	if err != nil {
		return usagef("the site does not answer: %v", err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return usagef("the site does not answer: %v", err)
	}
	if response.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(answer, &e)
		if e.Error == "" || response.StatusCode >= 500 {
			return usagef("%s answered %s. Is it a Carrel site?", address, response.Status)
		}
		return oauthRefusal(e.Error)
	}
	if json.Unmarshal(answer, into) != nil {
		return usagef("%s is not a Carrel site: its answer is no JSON", address)
	}
	return nil
}
