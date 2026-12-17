package carrel

import (
	"net/url"
	"strings"
	"testing"
)

// The invitation page names the account, and setting the password signs
// the person in through the usual sign-in, as web/accounts.js does (#1867).
func TestAnInvitationSignsInWithTheNewPassword(t *testing.T) {
	app := accountsApp(t)
	r, err := InviteAccount(app.Platform.Store, app.Platform.Config, "bob", false)
	must(err)
	token := strings.SplitN(str(r["invite_url"]), "#", 2)[1]
	if page := requestApp(app, "GET", "/accounts/invite", "", nil); !strings.Contains(page.Body.String(), `id="username"`) {
		t.Fatalf("invite page: %s", page.Body)
	}
	// Asking whose link it is uses nothing up.
	for range 2 {
		if code, out := postJSON(app, "/accounts/invite", D{"token": token, "who": true}, ""); code != 200 || out["username"] != "bob" {
			t.Fatalf("who: %d %v", code, out)
		}
	}
	if code, out := postJSON(app, "/accounts/invite", D{"token": "nope", "who": true}, ""); code != 400 || out["username"] != nil {
		t.Fatalf("who with a wrong token: %d %v", code, out)
	}
	code, done := postJSON(app, "/accounts/invite", D{"token": token, "password": "correct horse battery"}, "")
	if code != 200 || done["username"] != "bob" || done["next"] != "/signin" {
		t.Fatalf("set password: %d %v", code, done)
	}
	if code, _ := postJSON(app, "/accounts/invite", D{"token": token, "who": true}, ""); code != 400 {
		t.Fatalf("who after use: %d", code)
	}
	w := requestApp(app, "GET", str(done["next"]), "", map[string]string{"Host": "carrel.test"})
	to, _ := url.Parse(w.Header().Get("Location"))
	cookie := strings.Split(w.Header().Get("Set-Cookie"), ";")[0]
	code, in := postJSON(app, "/accounts/signin", D{"query": to.RawQuery, "username": done["username"], "password": "correct horse battery"}, "")
	if code != 200 {
		t.Fatalf("sign in: %d %v", code, in)
	}
	back, _ := url.Parse(str(in["redirect"]))
	w = requestApp(app, "GET", back.RequestURI(), "", map[string]string{"Cookie": cookie, "Host": "carrel.test"})
	if w.Code != 303 || w.Header().Get("Location") != "/" {
		t.Fatalf("callback: %d %s", w.Code, w.Header().Get("Location"))
	}
	session := strings.Split(w.Header().Get("Set-Cookie"), ";")[0]
	if code, body := whoami(app, session); code != 200 || !strings.Contains(body, `"username":"bob"`) {
		t.Fatalf("whoami: %d %s", code, body)
	}
}
