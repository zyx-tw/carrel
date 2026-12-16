package carrel

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

// accountsApp is a site with no issuer: Carrel accounts.
func accountsApp(t *testing.T) *App {
	s, err := OpenStore(filepath.Join(t.TempDir(), "state.db"))
	must(err)
	zone := specialZone
	t.Cleanup(func() { specialZone = zone })
	p := NewPlatform(s, &fakeBackend{inventory: D{}}, Config{Origin: "https://carrel.test", Domain: "test", NoGateway: true, NoMachines: true}.WithDefaults())
	t.Cleanup(func() { p.Close(); s.DB.Close() })
	return NewApp(p, nil)
}

// authenticator is a passkey device: one P-256 key per credential.
type authenticator struct {
	keys    map[string]*ecdsa.PrivateKey
	handles map[string][]byte
	count   uint32
}

func newAuthenticator() *authenticator {
	return &authenticator{keys: map[string]*ecdsa.PrivateKey{}, handles: map[string][]byte{}}
}

var b64url = base64.RawURLEncoding

func clientData(kind, challenge string) []byte {
	return encoded(D{"type": kind, "challenge": challenge, "origin": "https://carrel.test", "crossOrigin": false})
}

// create answers navigator.credentials.create for options.
func (a *authenticator) create(t *testing.T, options D) D {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	pk := obj(options["publicKey"])
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	handle, err := b64url.DecodeString(str(obj(pk["user"])["id"]))
	must(err)
	a.keys[string(id)], a.handles[string(id)] = key, handle
	x, y := make([]byte, 32), make([]byte, 32)
	key.PublicKey.X.FillBytes(x)
	key.PublicKey.Y.FillBytes(y)
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	must(err)
	rp := sha256.Sum256([]byte(str(obj(pk["rp"])["id"])))
	auth := append(append([]byte{}, rp[:]...), 0x45, 0, 0, 0, 0)
	auth = append(auth, make([]byte, 16)...)
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(id)))
	auth = append(append(auth, id...), cose...)
	att, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": auth})
	must(err)
	return D{"id": b64url.EncodeToString(id), "rawId": b64url.EncodeToString(id), "type": "public-key",
		"response": D{"clientDataJSON": b64url.EncodeToString(clientData("webauthn.create", str(pk["challenge"]))), "attestationObject": b64url.EncodeToString(att)}}
}

// get answers navigator.credentials.get with the one passkey it holds.
func (a *authenticator) get(t *testing.T, options D) D {
	pk := obj(options["publicKey"])
	for id, key := range a.keys {
		a.count++
		rp := sha256.Sum256([]byte(str(pk["rpId"])))
		auth := binary.BigEndian.AppendUint32(append(append([]byte{}, rp[:]...), 0x05), a.count)
		cd := clientData("webauthn.get", str(pk["challenge"]))
		sum := sha256.Sum256(cd)
		digest := sha256.Sum256(append(append([]byte{}, auth...), sum[:]...))
		sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
		must(err)
		return D{"id": b64url.EncodeToString([]byte(id)), "rawId": b64url.EncodeToString([]byte(id)), "type": "public-key",
			"response": D{"clientDataJSON": b64url.EncodeToString(cd), "authenticatorData": b64url.EncodeToString(auth), "signature": b64url.EncodeToString(sig), "userHandle": b64url.EncodeToString(a.handles[id])}}
	}
	t.Fatal("no passkey")
	return nil
}

func postJSON(app *App, path string, body D, cookie string) (int, D) {
	w := requestApp(app, "POST", path, string(encoded(body)), map[string]string{"Content-Type": "application/json", "Origin": "https://carrel.test", "Host": "carrel.test", "Cookie": cookie})
	var out D
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// passkey runs one passkey step at path: options, then the device's answer.
func passkey(t *testing.T, app *App, path string, first D, device func(*testing.T, D) D) (int, D) {
	t.Helper()
	return passkeyKeeping(t, app, path, first, D{}, device)
}

// passkeyKeeping is passkey with keep sent in both requests, as the
// invitation page sends its token.
func passkeyKeeping(t *testing.T, app *App, path string, first, keep D, device func(*testing.T, D) D) (int, D) {
	t.Helper()
	code, start := postJSON(app, path, merge(keep, first), "")
	if code != 200 {
		return code, start
	}
	return postJSON(app, path, merge(keep, D{"ceremony": start["ceremony"], "credential": device(t, obj(start["options"]))}), "")
}

// signIn goes from the home page's Sign in to a session cookie.
func accountSignIn(t *testing.T, app *App, device *authenticator) (int, D, string) {
	t.Helper()
	w := requestApp(app, "GET", "/signin", "", map[string]string{"Host": "carrel.test"})
	to, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != 302 || to.Path != "/accounts/signin" {
		t.Fatalf("signin: %d %s", w.Code, to)
	}
	oauthCookie := strings.Split(w.Header().Get("Set-Cookie"), ";")[0]
	if page := requestApp(app, "GET", to.RequestURI(), "", nil); page.Code != 200 || !strings.Contains(page.Body.String(), `src="/web/accounts.js`) {
		t.Fatalf("sign-in page: %d %s", page.Code, page.Body)
	}
	code, done := passkey(t, app, "/accounts/signin", D{"query": to.RawQuery}, device.get)
	if code != 200 {
		return code, done, ""
	}
	back, _ := url.Parse(str(done["redirect"]))
	if back.Query().Get("iss") != "https://carrel.test/accounts" {
		t.Fatalf("iss: %s", back)
	}
	w = requestApp(app, "GET", back.RequestURI(), "", map[string]string{"Cookie": oauthCookie, "Host": "carrel.test"})
	if w.Code != 303 {
		return w.Code, D{"body": w.Body.String()}, ""
	}
	return 200, done, strings.Split(w.Header().Get("Set-Cookie"), ";")[0]
}

func whoami(app *App, cookie string) (int, string) {
	w := requestApp(app, "POST", "/v1/tools/whoami", "{}", map[string]string{"Cookie": cookie, "Origin": "https://carrel.test", "Host": "carrel.test"})
	return w.Code, w.Body.String()
}

// A site with no issuer: the first admin comes from an invitation printed on
// the server, signs in with a passkey and gets the site's pages; a person who
// signs up waits for an admin; a revoked account stops at its next call.
func TestCarrelAccountsSignInWithPasskeys(t *testing.T) {
	app := accountsApp(t)
	s := app.Platform.Store
	// No accounts: no sign-in and no sign-up.
	w := requestApp(app, "GET", "/signin", "", map[string]string{"Host": "carrel.test"})
	to, _ := url.Parse(w.Header().Get("Location"))
	if page := requestApp(app, "GET", to.RequestURI(), "", nil); !strings.Contains(page.Body.String(), "no accounts yet") || strings.Contains(page.Body.String(), `data-step="`) {
		t.Fatalf("closed sign-in: %s", page.Body)
	}
	invite, err := InviteAccount(s, app.Platform.Config, "alice", true)
	must(err)
	link, _ := url.Parse(str(invite["invite_url"]))
	// The token is only in the fragment: no request line carries it.
	if link.Path != "/accounts/invite" || link.Fragment == "" {
		t.Fatalf("invite link: %s", link)
	}
	if page := requestApp(app, "GET", link.Path, "", nil); page.Code != 200 || !strings.Contains(page.Body.String(), `data-step="invite-password"`) || strings.Contains(page.Body.String(), "passkey") {
		t.Fatalf("invite page: %d %s", page.Code, page.Body)
	}
	// A link made before the move goes to the fragment form.
	if w := requestApp(app, "GET", "/accounts/invite/"+link.Fragment, "", nil); w.Code != 303 || w.Header().Get("Location") != "/accounts/invite#"+link.Fragment {
		t.Fatalf("old link: %d %s", w.Code, w.Header().Get("Location"))
	}
	alice := newAuthenticator()
	if code, out := passkeyKeeping(t, app, link.Path, D{}, D{"token": link.Fragment}, alice.create); code != 200 || out["next"] != "/signin" {
		t.Fatalf("invite: %d %v", code, out)
	}
	if code, out := postJSON(app, link.Path, D{"token": link.Fragment}, ""); code != 400 || !strings.Contains(str(out["message"]), "expired") {
		t.Fatalf("used invitation: %d %v", code, out)
	}
	code, out, cookie := accountSignIn(t, app, alice)
	if code != 200 || cookie == "" {
		t.Fatalf("alice signs in: %d %v", code, out)
	}
	if code, body := whoami(app, cookie); code != 200 || !strings.Contains(body, `"username":"alice"`) || !strings.Contains(body, `"admin":true`) {
		t.Fatalf("whoami: %d %s", code, body)
	}
	// Nobody signs themselves up: the page and its step are gone.
	for _, m := range []string{"GET", "POST"} {
		if w := requestApp(app, m, "/accounts/signup", `{"username":"mallory"}`, map[string]string{"Content-Type": "application/json"}); w.Code != 404 && w.Code != 405 {
			t.Fatalf("%s sign-up: %d", m, w.Code)
		}
	}
	// Revoking ends the session at its next call.
	a := accountByName(s, "alice")
	a["state"] = accountRevoked
	s.SitePut(accountKind, str(a["sub"]), a)
	if code, _ := whoami(app, cookie); code != 401 {
		t.Fatalf("revoked whoami: %d", code)
	}
}

// An agent authorizes through /oauth/authorize, signs in on the same page and
// gets tokens Carrel issued; refresh rotates them.
func TestAnAgentSignsInWithACarrelAccount(t *testing.T) {
	app := accountsApp(t)
	invite, err := InviteAccount(app.Platform.Store, app.Platform.Config, "alice", false)
	must(err)
	link, _ := url.Parse(str(invite["invite_url"]))
	alice := newAuthenticator()
	if code, out := passkeyKeeping(t, app, link.Path, D{}, D{"token": link.Fragment}, alice.create); code != 200 {
		t.Fatalf("invite: %d %v", code, out)
	}
	callback := "http://127.0.0.1:4567/callback"
	code, client := postJSON(app, "/oauth/register", D{"redirect_uris": []string{callback}, "client_name": "Claude"}, "")
	if code != 201 && code != 200 {
		t.Fatalf("register: %d %v", code, client)
	}
	verifier := random(48)
	w := requestApp(app, "GET", "/oauth/authorize?"+url.Values{"client_id": {str(client["client_id"])}, "redirect_uri": {callback}, "response_type": {"code"}, "state": {"s1"},
		"code_challenge": {challenge(verifier)}, "code_challenge_method": {"S256"}, "resource": {"https://carrel.test/mcp"}}.Encode(), "", map[string]string{"Host": "carrel.test"})
	to, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != 302 || to.Path != "/accounts/signin" {
		t.Fatalf("authorize: %d %s %s", w.Code, to, w.Body)
	}
	cookie := strings.Split(w.Header().Get("Set-Cookie"), ";")[0]
	code, done := passkey(t, app, "/accounts/signin", D{"query": to.RawQuery}, alice.get)
	if code != 200 {
		t.Fatalf("passkey: %d %v", code, done)
	}
	back, _ := url.Parse(str(done["redirect"]))
	w = requestApp(app, "GET", back.RequestURI(), "", map[string]string{"Cookie": cookie, "Host": "carrel.test"})
	m := regexp.MustCompile(`name="consent" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	nonce := ""
	if m != nil {
		nonce = m[1]
	}
	if w.Code != 200 || nonce == "" {
		t.Fatalf("consent page: %d %s", w.Code, w.Body)
	}
	w = requestApp(app, "POST", "/oauth/consent", url.Values{"consent": {nonce}, "allow": {"yes"}}.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Cookie": cookie, "Origin": "https://carrel.test", "Host": "carrel.test"})
	granted, _ := url.Parse(w.Header().Get("Location"))
	if granted.Query().Get("code") == "" {
		t.Fatalf("consent: %d %s %s", w.Code, w.Header().Get("Location"), w.Body)
	}
	token := func(form url.Values) D {
		w := requestApp(app, "POST", "/oauth/token", form.Encode(), map[string]string{"Content-Type": "application/x-www-form-urlencoded", "Host": "carrel.test"})
		var out D
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != 200 {
			t.Fatalf("token: %d %s", w.Code, w.Body)
		}
		return out
	}
	tokens := token(url.Values{"grant_type": {"authorization_code"}, "client_id": {str(client["client_id"])}, "code": {granted.Query().Get("code")}, "code_verifier": {verifier}, "redirect_uri": {callback}})
	call := func(access string) *httptest.ResponseRecorder {
		return requestApp(app, "POST", "/v1/tools/whoami", "{}", map[string]string{"Authorization": "Bearer " + access, "Host": "carrel.test"})
	}
	if w := call(str(tokens["access_token"])); w.Code != 200 || !strings.Contains(w.Body.String(), `"username":"alice"`) {
		t.Fatalf("agent whoami: %d %s", w.Code, w.Body)
	}
	fresh := token(url.Values{"grant_type": {"refresh_token"}, "client_id": {str(client["client_id"])}, "refresh_token": {str(tokens["refresh_token"])}})
	if fresh["access_token"] == tokens["access_token"] || call(str(fresh["access_token"])).Code != 200 {
		t.Fatalf("refresh: %v", fresh)
	}
}

// The admin tools create, approve, reject and revoke accounts; a
// site with an issuer refuses them and names where people are added.
func TestAdminsManageCarrelAccounts(t *testing.T) {
	app := accountsApp(t)
	s := app.Platform.Store
	ctx := t.Context()
	_, err := InviteAccount(s, app.Platform.Config, "alice", true)
	must(err)
	alice := accountByName(s, "alice")
	admin := D{"sub": alice["sub"], "username": "alice", "admin": true, "projects": []string{}}
	call := func(tool string, args D) D { return app.Call(ctx, tool, args, admin) }
	r := call("account_create", D{"username": "bob"})
	if !boolean(r["ok"]) || !strings.HasPrefix(str(r["invite_url"]), "https://carrel.test/accounts/invite#") {
		t.Fatalf("create: %v", r)
	}
	if r := call("account_create", D{"username": "Bad Name"}); boolean(r["ok"]) {
		t.Fatalf("bad name: %v", r)
	}
	s.Transaction(func(tx *Store) { newAccount(tx, "", "carol", accountPending, false) })
	if r := call("account_approve", D{"username": "carol"}); obj(r["account"])["state"] != accountActive || r["changed"] != true {
		t.Fatalf("approve: %v", r)
	}
	if r := call("account_approve", D{"username": "carol"}); r["changed"] != false {
		t.Fatalf("approve again: %v", r)
	}
	if r := call("account_reject", D{"username": "carol"}); boolean(r["ok"]) {
		t.Fatalf("reject an active account: %v", r)
	}
	if r := call("account_revoke", D{"username": "carol", "dry_run": true}); obj(r["account"])["state"] != accountRevoked || accountByName(s, "carol")["state"] != accountActive {
		t.Fatalf("dry run: %v", r)
	}
	if r := call("account_revoke", D{"username": "carol"}); obj(r["account"])["state"] != accountRevoked {
		t.Fatalf("revoke: %v", r)
	}
	// carol never set up a passkey, so approving leaves her waiting for one.
	if r := call("account_approve", D{"username": "carol"}); obj(r["account"])["state"] != accountInvited {
		t.Fatalf("approve a revoked account: %v", r)
	}
	if r := call("account_revoke", D{"username": "alice"}); boolean(r["ok"]) {
		t.Fatalf("revoke yourself: %v", r)
	}
	list := call("account_list", D{})
	if n := len(list["accounts"].([]D)); n != 3 || strings.Contains(string(encoded(list)), "passkeys") {
		t.Fatalf("list: %v", list)
	}
	if r := app.Call(ctx, "account_list", D{}, D{"sub": "x", "username": "x", "admin": false, "projects": []string{}}); boolean(r["ok"]) {
		t.Fatalf("a member lists accounts: %v", r)
	}
	other, _ := noMachinesApp(t)
	r = other.Call(ctx, "account_list", D{}, person("carol", true))
	if e := obj(r["error"]); e["code"] != "unsupported" || e["issuer_admin_url"] != "https://issuer.test" {
		t.Fatalf("issuer site: %v", r)
	}
}

// An invite for an existing name gives admin only when its link is used, and
// takes an unapproved sign-up's name over without its passkey (review of
// 2026-12-07).
func TestAnInviteGivesAdminOnlyWhenUsed(t *testing.T) {
	app := accountsApp(t)
	s := app.Platform.Store
	s.Transaction(func(tx *Store) {
		a := newAccount(tx, "", "eve", accountPending, false)
		a.D["passkeys"] = `[{"id":"ZXZl"}]`
		a.D["signup_from"] = "x"
		tx.SitePut(accountKind, str(a.D["sub"]), a.D)
		newAccount(tx, "", "dave", accountActive, false)
	})
	for _, name := range []string{"eve", "dave"} {
		r, err := InviteAccount(s, app.Platform.Config, name, true)
		must(err)
		if boolean(accountByName(s, name)["admin"]) {
			t.Fatalf("%s is an admin before the link was used", name)
		}
		_, token, _ := strings.Cut(str(r["invite_url"]), "#")
		if i := s.OAuthGet("account_invite", digest(token)); !boolean(i["admin"]) {
			t.Fatalf("%s's invite does not carry admin: %v", name, i)
		}
	}
	eve := accountByName(s, "eve")
	if eve["state"] != accountInvited || eve["passkeys"] != "[]" || eve["signup_from"] != nil {
		t.Fatalf("the sign-up kept its hold: %v", eve)
	}
}

// A used link replaces every way in: the passkey of a lost device stops when
// the person sets a password, and a lost password stops when they set a
// passkey (#1804).
func TestAUsedLinkClearsTheOtherWayToSignIn(t *testing.T) {
	const password = "correct horse battery"
	app := accountsApp(t)
	link := func() D {
		r, err := InviteAccount(app.Platform.Store, app.Platform.Config, "alice", false)
		must(err)
		_, token, _ := strings.Cut(str(r["invite_url"]), "#")
		return D{"token": token}
	}
	setPasskey := func(device *authenticator) {
		t.Helper()
		if code, out := passkeyKeeping(t, app, "/accounts/invite", D{}, link(), device.create); code != 200 {
			t.Fatalf("set a passkey: %d %v", code, out)
		}
	}
	withPassword := func() (int, D) {
		w := requestApp(app, "GET", "/signin", "", map[string]string{"Host": "carrel.test"})
		to, _ := url.Parse(w.Header().Get("Location"))
		return postJSON(app, "/accounts/signin", D{"query": to.RawQuery, "username": "alice", "password": password}, "")
	}

	lost := newAuthenticator()
	setPasskey(lost)
	// A link nobody used yet changes nothing.
	next := link()
	if code, out, _ := accountSignIn(t, app, lost); code != 200 {
		t.Fatalf("the passkey before the link is used: %d %v", code, out)
	}
	if code, out := postJSON(app, "/accounts/invite", merge(next, D{"password": password}), ""); code != 200 {
		t.Fatalf("set a password: %d %v", code, out)
	}
	if code, out, cookie := accountSignIn(t, app, lost); code != 400 || str(out["message"]) != "That passkey is not for an account here." || cookie != "" {
		t.Fatalf("the old passkey after a new password: %d %v", code, out)
	}
	if code, out := withPassword(); code != 200 {
		t.Fatalf("the new password: %d %v", code, out)
	}

	found := newAuthenticator()
	setPasskey(found)
	if code, out := withPassword(); code != 400 || str(out["message"]) != "The username or password is wrong." {
		t.Fatalf("the old password after a new passkey: %d %v", code, out)
	}
	if code, out, _ := accountSignIn(t, app, found); code != 200 {
		t.Fatalf("the new passkey: %d %v", code, out)
	}
}
