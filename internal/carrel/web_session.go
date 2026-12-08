package carrel

import (
	"context"
	"errors"
	"hash/fnv"
	"net/http"
	"net/url"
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
	// webSessionTTL is the longest a session lasts, refreshed or not. The
	// issuer ends it sooner when it refuses the refresh token.
	webSessionTTL = 12 * 3600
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
		o.Store.OAuthPop("web", old)
	}
	id := random(32)
	o.Store.OAuthPut("web", digest(id), D{
		"access": tokens["access_token"], "refresh": tokens["refresh_token"], "id": tokens["id_token"],
		"expires": time.Now().Unix() + int64(intAt(tokens, "expires_in", 60)), "created": time.Now().Unix(),
	}, webSessionTTL)
	// Lax, not Strict: the first page after the issuer's redirect is a
	// cross-site navigation and must carry the cookie. Requests that change
	// something are checked for the site's own Origin (sameOrigin).
	http.SetCookie(w, &http.Cookie{Name: webCookie, Value: id, MaxAge: webSessionTTL, HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode, Path: "/"})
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
	if s == nil || time.Now().Unix()-int64(integer(s["created"])) > webSessionTTL {
		return "", errNoSession
	}
	if time.Now().Unix() < int64(integer(s["expires"]))-webRefreshEarly {
		return str(s["access"]), nil
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	lock := &o.locks[h.Sum32()%uint32(len(o.locks))]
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
	remaining := webSessionTTL - int(time.Now().Unix()-int64(integer(s["created"])))
	o.Store.OAuthPut("web", id, s, max(1, remaining))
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

// signOut ends the session: the issuer revokes its refresh token, carrel
// forgets the tokens and the browser drops the cookie. When the issuer has
// an end_session_endpoint the browser goes there too (RP-initiated logout),
// so the issuer's own session ends and the next sign-in asks for the account
// again; the issuer sends it back to the home page, which must be a
// post-logout redirect URI of the client.
func (o *OAuth) signOut(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r, o.Origin) {
		http.Error(w, "forbidden", 403)
		return
	}
	next := "/"
	if id := sessionID(r); id != "" {
		if s := o.Store.OAuthPop("web", id); s != nil {
			if _, ok := o.endpoints.lookup(o.Issuer, "revocation_endpoint"); ok && str(s["refresh"]) != "" {
				_, _, _ = o.upstream(r.Context(), "revocation_endpoint", url.Values{"client_id": {o.ClientID}, "token": {str(s["refresh"])}, "token_type_hint": {"refresh_token"}})
			}
			if end, ok := o.endpoints.lookup(o.Issuer, "end_session_endpoint"); ok && str(s["id"]) != "" {
				if u, err := url.Parse(end); err == nil && u.Scheme == "https" {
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
	http.Redirect(w, r, next, 303)
}
