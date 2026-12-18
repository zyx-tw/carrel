package carrel

import (
	"context"
	"errors"
	"hash/fnv"
	"html"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// The site's own pages are one more client of the tools. A person who signs
// in on the home page gets a session: carrel keeps the issuer's tokens on the
// server, and the browser holds only an HttpOnly cookie that names them. The
// pages call POST /v1/tools/<name> with that cookie, and bearerMember turns it
// into the same verified identity a bearer token gives, so a page can do
// exactly what the person's own agent can, with the same checks and the same
// audit record.

const (
	webCookie = "__Host-carrel_session"
	// webSessionIdle ends a session nobody has used for this long: each
	// refresh of its access token starts the time again. It matches the
	// offline refresh token the issuer gives (offline_access, 30 days idle
	// in Keycloak's default), so a member stays signed in on a device they
	// use every week (#1934). The issuer ends it sooner when it refuses the
	// refresh token: an account disabled or removed from the lab.
	webSessionIdle = 30 * 24 * 3600
	// webSessionMax is the longest a session lasts, used or not. The
	// browser keeps the cookie this long; the server's row decides.
	webSessionMax = 90 * 24 * 3600
	// webRefreshEarly refreshes an access token this many seconds before it
	// expires, so a call does not race the expiry.
	webRefreshEarly = 30
)

var errNoSession = errors.New("no session")

// startSession keeps tokens from a home page sign-in and sets the cookie.
func (o *OAuth) startSession(w http.ResponseWriter, r *http.Request, tokens D) {
	// A sign-in from a browser that still holds a session replaces it, so
	// the old row does not live on until its TTL (review #1554).
	if old := sessionID(r); old != "" {
		lock := o.sessionLock(old)
		lock.Lock()
		o.Store.OAuthPop("web", old)
		lock.Unlock()
	}
	id := random(32)
	o.Store.OAuthPut("web", digest(id), D{
		"access": tokens["access_token"], "refresh": tokens["refresh_token"], "id": tokens["id_token"],
		"expires": time.Now().Unix() + int64(intAt(tokens, "expires_in", 60)), "created": time.Now().Unix(),
	}, webSessionIdle)
	// Lax, not Strict: the first page after the issuer's redirect is a
	// cross-site navigation and must carry the cookie. Requests that change
	// something are checked for the site's own Origin (sameOrigin).
	http.SetCookie(w, &http.Cookie{Name: webCookie, Value: id, MaxAge: webSessionMax, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, Path: "/"})
}

// sessionID is the session cookie's digest, or "" without one.
func sessionID(r *http.Request) string {
	c, err := r.Cookie(webCookie)
	if err != nil || c.Value == "" || len(c.Value) > 200 {
		return ""
	}
	return digest(c.Value)
}

// sessionAccess returns the session's access token, refreshed when it is
// about to expire. A session the issuer no longer honours is deleted.
func (o *OAuth) sessionAccess(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", errNoSession
	}
	s := o.Store.OAuthGet("web", id)
	if s == nil || time.Now().Unix()-int64(integer(s["created"])) > webSessionMax {
		return "", errNoSession
	}
	if time.Now().Unix() < int64(integer(s["expires"]))-webRefreshEarly {
		return str(s["access"]), nil
	}
	lock := o.sessionLock(id)
	lock.Lock()
	defer lock.Unlock()
	// Another request may have refreshed it while this one waited.
	if s = o.Store.OAuthGet("web", id); s == nil {
		return "", errNoSession
	}
	if time.Now().Unix() < int64(integer(s["expires"]))-webRefreshEarly {
		return str(s["access"]), nil
	}
	if str(s["refresh"]) == "" {
		o.Store.OAuthPop("web", id)
		return "", errNoSession
	}
	tokens, status, err := o.upstream(ctx, "token_endpoint", url.Values{"client_id": {o.ClientID}, "grant_type": {"refresh_token"}, "refresh_token": {str(s["refresh"])}})
	access, _ := tokens["access_token"].(string)
	if err != nil || status != 200 || access == "" {
		refusedExchange("refresh_token", tokens, status, err)
		if status >= 400 && status < 500 {
			o.Store.OAuthPop("web", id)
			return "", errNoSession
		}
		return "", IssuerUnavailable{errors.New("refresh failed")}
	}
	s["access"], s["expires"] = access, time.Now().Unix()+int64(intAt(tokens, "expires_in", 60))
	if refresh, ok := tokens["refresh_token"].(string); ok && refresh != "" {
		s["refresh"] = refresh
	}
	if idToken, ok := tokens["id_token"].(string); ok && idToken != "" {
		s["id"] = idToken
	}
	remaining := webSessionMax - int(time.Now().Unix()-int64(integer(s["created"])))
	o.Store.OAuthPut("web", id, s, max(1, min(webSessionIdle, remaining)))
	return access, nil
}

// sessionWho verifies the request's session as bearerMember verifies a token.
func (o *OAuth) sessionWho(r *http.Request) (D, error) {
	access, err := o.sessionAccess(r.Context(), sessionID(r))
	if err != nil {
		return nil, err
	}
	return o.Verifier.Verify(r.Context(), access)
}

// sameOrigin tells whether a cookie request comes from the site's own pages.
// A browser sends Origin with every POST; a GET from another site cannot read
// the answer (no CORS headers), but Sec-Fetch-Site refuses it anyway.
func sameOrigin(r *http.Request, origin string) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if o := r.Header.Get("Origin"); o != "" {
		return o == origin
	}
	return r.Method == "GET" || r.Method == "HEAD"
}

// sessionLock serialises the writes to one web session: a refresh and a
// sign-out of the same session must not interleave, or the refresh would
// put back the session the sign-out removed.
func (o *OAuth) sessionLock(id string) *sync.Mutex {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	return &o.locks[h.Sum32()%uint32(len(o.locks))]
}

// signOut ends the session: the issuer revokes its refresh token, carrel
// forgets the tokens and the browser drops the cookie. When the issuer has
// an end_session_endpoint on its own host the browser goes there too
// (RP-initiated logout), so the issuer's own session ends and the next
// sign-in asks for the account again; the issuer sends it back to the home
// page, which must be a post-logout redirect URI of the client.
//
// The answer is a page, not a redirect: a browser holds a form POST's
// redirects to the page's form-action ('self'), and would stop one to the
// issuer (#1578 review). The page goes on by itself with a meta refresh,
// sends no Referer and is not stored, since its link carries the ID token.
// Without an issuer step the page says the person is signed out: on an
// organization's site / would sign them straight back in.
func (o *OAuth) signOut(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r, o.Origin) {
		http.Error(w, "forbidden", 403)
		return
	}
	next := ""
	if id := sessionID(r); id != "" {
		lock := o.sessionLock(id)
		lock.Lock()
		s := o.Store.OAuthPop("web", id)
		lock.Unlock()
		if s != nil {
			if _, ok := o.endpoints.lookup(o.Issuer, "revocation_endpoint"); ok && str(s["refresh"]) != "" {
				_, _, _ = o.upstream(r.Context(), "revocation_endpoint", url.Values{"client_id": {o.ClientID}, "token": {str(s["refresh"])}, "token_type_hint": {"refresh_token"}})
			}
			issuer, _ := url.Parse(o.Issuer)
			if end, ok := o.endpoints.lookup(o.Issuer, "end_session_endpoint"); ok && str(s["id"]) != "" && issuer != nil {
				if u, err := url.Parse(end); err == nil && u.Scheme == "https" && u.Host == issuer.Host {
					q := u.Query()
					q.Set("id_token_hint", str(s["id"]))
					q.Set("client_id", o.ClientID)
					q.Set("post_logout_redirect_uri", o.Origin+"/")
					u.RawQuery = q.Encode()
					next = u.String()
				}
			}
		}
	}
	http.SetCookie(w, &http.Cookie{Name: webCookie, Value: "", MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, Path: "/"})
	if next != "" {
		link := html.EscapeString(next)
		writePage(w, o.Theme, sitePage{Title: "Signing out", MainClass: "spotlight", NoReferrer: true,
			Head: `<meta http-equiv="refresh" content="0;url=` + link + `">`,
			Main: `<div class="status-page"><div><h1 class="headline">Signing out</h1></div><a class="btn default" href="` + link + `">Continue</a></div>`})
		return
	}
	action := `<a class="btn default" href="/signin">Sign in</a>`
	if o.Product {
		action = `<a class="btn default" href="/">Go home</a>`
	}
	o.statusPage(w, 200, "Signed out", "", action)
}
