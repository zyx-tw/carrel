package carrel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Clients that register themselves with Carrel Auth (#1615): MCP clients
// through dynamic registration (RFC 7591), or a Client ID Metadata Document,
// a client_id that is an https URL Carrel fetches. zitadel/oidc implements
// neither; both clients are public and use PKCE S256.

const (
	opDynamicKind = "op_dynamic"
	opMetaKind    = "op_metadata"
	opConsentKind = "op_consent"
	// A registration lasts a day unless it reaches a token, as with
	// /oauth/register; then it lasts 90 days from its last token.
	opDynamicLongTTL = 90 * 86400
	opMetaTTL        = 3600
	opMetaMaxBytes   = 5 << 10
	opConsentTTL     = 90 * 86400
	// The site fetches at most this many documents a minute, and keeps
	// at most maxClients of them.
	opMetaFetchesPerMinute = 30
	clientAdmin            = "admin"
	clientDynamic          = "dynamic"
	clientMetadata         = "metadata"
)

// metadataClient fetches Client ID Metadata Documents. It is the webhook
// client: it checks the address after resolution, follows no redirect and
// uses no proxy. Tests replace it.
var metadataClient = func() *http.Client { return webhookClient }

// client finds a client: registered by an admin, registered dynamically, or
// described by the metadata document at its client_id. The source says
// which; nil when there is none.
func (p *authProvider) client(ctx context.Context, id string) D {
	if c := p.store.SiteGet(opClientKind, id); c != nil {
		return merge(c, D{"source": clientAdmin})
	}
	if c := p.store.OAuthGet(opDynamicKind, id); c != nil {
		return merge(c, D{"source": clientDynamic})
	}
	if strings.HasPrefix(id, "https://") {
		return p.metadataClient(ctx, id)
	}
	return nil
}

// metadataURLFault says why a client_id cannot be a metadata URL, or "".
func metadataURLFault(id string) string {
	u, err := url.Parse(id)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Path == "" || u.Path == "/" || len(id) > 512 {
		return "client_id is an https URL with a path, and no user, query or fragment"
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return "client_id has no dot segments"
		}
	}
	return ""
}

func (p *authProvider) metadataClient(ctx context.Context, id string) D {
	if metadataURLFault(id) != "" {
		return nil
	}
	if c := p.store.OAuthGet(opMetaKind, digest(id)); c != nil {
		if boolean(c["refused"]) {
			return nil
		}
		return merge(c, D{"source": clientMetadata})
	}
	if ctx.Value(fetchKey{}) != true || !p.mayFetch() {
		return nil
	}
	c, err := fetchClientMetadata(ctx, id)
	if err != nil {
		slog.Warn("client_metadata_refused", "client_id", id, "error", err.Error())
		// A refusal is cached too, briefly, so one link cannot make Carrel
		// fetch on every request.
		p.store.OAuthPut(opMetaKind, digest(id), D{"refused": true}, 60)
		return nil
	}
	p.store.OAuthPut(opMetaKind, digest(id), c, opMetaTTL)
	return merge(c, D{"source": clientMetadata})
}

// fetchKey marks a request that may fetch a metadata document.
type fetchKey struct{}

// mayFetch spends one of the minute's fetches, while the cache has room.
func (p *authProvider) mayFetch() bool {
	if integer(p.store.Rows("SELECT count(*) AS n FROM oauth WHERE kind=?", opMetaKind)[0]["n"]) >= maxClients {
		return false
	}
	return p.fetches.spend()
}

// fetchBudget counts metadata document fetches in the current minute.
type fetchBudget struct {
	mu     sync.Mutex
	minute int64
	n      int
}

// spend takes one of the minute's opMetaFetchesPerMinute fetches.
func (b *fetchBudget) spend() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if m := time.Now().Unix() / 60; m != b.minute {
		b.minute, b.n = m, 0
	}
	b.n++
	return b.n <= opMetaFetchesPerMinute
}

func fetchClientMetadata(ctx context.Context, id string) (D, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", id, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := metadataClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("status " + resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, opMetaMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > opMetaMaxBytes {
		return nil, errors.New("the document is over 5 KB")
	}
	var doc D
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, errors.New("the document is not a JSON object")
	}
	if str(doc["client_id"]) != id {
		return nil, errors.New("the document's client_id is not its URL")
	}
	if m := str(doc["token_endpoint_auth_method"]); m != "" && m != "none" {
		return nil, errors.New("token_endpoint_auth_method is not none")
	}
	// A client that lists the methods it supports must list none: one that
	// signs its requests is not a public client (CIMD draft, section 5).
	if methods, ok := doc["token_endpoint_auth_methods_supported"]; ok && !contains(methods, "none") {
		return nil, errors.New("token_endpoint_auth_methods_supported does not include none")
	}
	host := mustParse(id).Hostname()
	uris := stringList(doc["redirect_uris"])
	if len(uris) == 0 || len(uris) > 10 {
		return nil, errors.New("redirect_uris has 1 to 10 entries")
	}
	for _, u := range uris {
		if !loopbackRedirect(u) && !httpsOnHost(u, host) {
			return nil, errors.New("redirect URI " + u + " is neither loopback http nor https on " + host)
		}
	}
	return D{"client_id": id, "name": clientName(doc["client_name"], host), "redirect_uris": uris, "auth_method": "none"}, nil
}

func mustParse(s string) *url.URL {
	u, _ := url.Parse(s)
	return u
}

func clientName(v any, fallback string) string {
	name := []rune(strings.TrimSpace(str(v)))
	if len(name) == 0 {
		return fallback
	}
	if len(name) > 100 {
		name = name[:100]
	}
	return string(name)
}

// loopbackRedirect is an http redirect URI on this computer (RFC 8252 7.3).
func loopbackRedirect(s string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" {
		return false
	}
	h := u.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func httpsOnHost(s, host string) bool {
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Fragment == "" && strings.EqualFold(u.Hostname(), host)
}

// register is dynamic client registration (RFC 7591) for public clients.
// Redirect URIs are loopback http, or an address the site lists.
func (p *authProvider) register(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if integer(p.store.Rows("SELECT count(*) AS n FROM oauth WHERE kind=?", opDynamicKind)[0]["n"]) >= maxClients {
		oauthError(w, "temporarily_unavailable", 503)
		return
	}
	var data D
	if json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&data) != nil {
		jsonResponse(w, 400, D{"error": "invalid_client_metadata", "error_description": "The body is not a JSON object"})
		return
	}
	uris := stringList(data["redirect_uris"])
	if len(uris) == 0 || len(uris) > 5 {
		jsonResponse(w, 400, D{"error": "invalid_redirect_uri", "error_description": "Give 1 to 5 redirect_uris"})
		return
	}
	for _, u := range uris {
		if !loopbackRedirect(u) && !slices.Contains(p.hosted, u) {
			jsonResponse(w, 400, D{"error": "invalid_redirect_uri", "error_description": u + " is neither loopback http nor an address this site lists"})
			return
		}
	}
	if m := str(data["token_endpoint_auth_method"]); m != "" && m != "none" {
		jsonResponse(w, 400, D{"error": "invalid_client_metadata", "error_description": "Only public clients register here: token_endpoint_auth_method none"})
		return
	}
	c := D{"client_id": "carrel-" + random(24), "name": clientName(data["client_name"], "MCP client"), "redirect_uris": uris, "auth_method": "none", "created_at": time.Now().Unix()}
	p.store.OAuthPut(opDynamicKind, str(c["client_id"]), c, registrationTTL)
	jsonResponse(w, 201, D{"client_id": c["client_id"], "client_id_issued_at": c["created_at"], "client_name": c["name"], "redirect_uris": uris,
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}})
}

// keepDynamic extends a dynamic registration, or a cached metadata
// document, that reached a token: refreshing it later fetches nothing.
func (p *authProvider) keepDynamic(tx *Store, clientID string) {
	if c := tx.OAuthGet(opDynamicKind, clientID); c != nil {
		tx.OAuthPut(opDynamicKind, clientID, c, opDynamicLongTTL)
	}
	if c := tx.OAuthGet(opMetaKind, digest(clientID)); c != nil && !boolean(c["refused"]) {
		tx.OAuthPut(opMetaKind, digest(clientID), c, opDynamicLongTTL)
	}
}

// carrelToken is the stored access token behind a token Carrel Auth issued
// for Carrel's own MCP endpoint, or nil. A token issued for the portal, or
// for any audience without Carrel's resource, is refused here.
func (p *authProvider) carrelToken(token string) D {
	plain, err := p.op.Crypto().Decrypt(token)
	if err != nil {
		return nil
	}
	id, sub, ok := strings.Cut(plain, ":")
	if !ok {
		return nil
	}
	t := p.store.OAuthGet(opAccessKind, digest(id))
	if t == nil || str(t["sub"]) != sub {
		return nil
	}
	aud := stringList(t["aud"])
	if !slices.Contains(aud, p.origin+"/mcp") && !slices.Contains(aud, p.origin+"/mcp/read-only") {
		return nil
	}
	return t
}

// needsConsent reports whether sub has to approve a client before it gets
// a code: every client an admin did not register, once per account.
func (p *authProvider) needsConsent(ctx context.Context, a *opAuthRequest, sub string) bool {
	c := p.client(ctx, a.GetClientID())
	if c == nil {
		return true
	}
	return c["source"] != clientAdmin && p.store.OAuthGet(opConsentKind, digest(sub+"\n"+a.GetClientID())) == nil
}

func (p *authProvider) consent(tx *Store, a *opAuthRequest, sub string) {
	tx.OAuthPut(opConsentKind, digest(sub+"\n"+a.GetClientID()), D{"sub": sub, "client_id": a.GetClientID()}, opConsentTTL)
}

// clientLine names the client and where it sends the browser back, for a
// client an admin did not register; "" for one an admin did.
func (p *authProvider) clientLine(ctx context.Context, a *opAuthRequest) (name, where string) {
	c := p.client(ctx, a.GetClientID())
	if c == nil || c["source"] == clientAdmin {
		return "", ""
	}
	where = mustParse(a.GetRedirectURI()).Hostname()
	if loopbackRedirect(a.GetRedirectURI()) {
		where = "this computer"
	}
	return str(c["name"]), where
}
