package carrel

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// Client ID Metadata Documents at /oauth (#1663, MCP 2026-07-28): a client
// whose client_id is an https URL is described by the JSON document at that
// URL, so it needs no registration. The fetch is the local issuer's
// (fetchClientMetadata): the webhook client, 5 KB, 5 seconds, client_id
// equal to its URL, a public client, and redirect URIs that are loopback
// http or https on the client_id's own host; /oauth then keeps only those a
// registration may name (registrable). A document is cached for an
// hour, a refusal for a minute, and the site fetches at most
// opMetaFetchesPerMinute documents a minute.

// oauthMetaKind caches the documents /oauth fetched, by the digest of
// their URL: apart from the local issuer's, whose rows carry its own fields.
const oauthMetaKind = "oauth_metadata"

// oauthClient finds the client a request names: a registered one, or the
// one its metadata document describes. nil when there is none.
//
// A document's row keeps 2 things apart. fetched_at says whether it is
// fresh: authorize (fetch) loads it again after opMetaTTL, so a new
// callback list takes effect. The row's own lifetime is how long carrel
// keeps the client for codes and grants already issued: the token and
// revocation endpoints, which anyone may call, never fetch and read the
// row however old it is.
func (o *OAuth) oauthClient(ctx context.Context, id string, fetch bool) D {
	if c := o.Store.OAuthGet("client", id); c != nil {
		return c
	}
	if metadataURLFault(id) != "" {
		return nil
	}
	kept := o.Store.OAuthGet(oauthMetaKind, digest(id))
	if kept != nil && boolean(kept["refused"]) {
		return nil
	}
	if !fetch {
		return kept
	}
	if kept != nil && time.Now().Unix()-int64(num(kept["fetched_at"])) < opMetaTTL {
		return kept
	}
	if !o.mayFetch() {
		return nil
	}
	doc, err := fetchClientMetadata(ctx, id)
	// The document's redirects pass the rule a registration does (#1661):
	// Carrel starts machines, so a sign-in goes only to a hosted client's
	// exact address, a loopback one or the Gemini relay, never to any host
	// that publishes a document.
	var redirects []string
	if err == nil {
		for _, u := range stringList(doc["redirect_uris"]) {
			if o.registrable(u) || loopbackRedirect(u) {
				redirects = append(redirects, u)
			}
		}
		if len(redirects) == 0 {
			err = errors.New("no redirect URI is one /oauth accepts")
		}
	}
	if err != nil {
		slog.Warn("client_metadata_refused", "client_id", id, "error", err.Error())
		// A refusal is kept briefly, so one link cannot make Carrel fetch on
		// every request; a client carrel already keeps for its grants stays.
		if kept == nil {
			o.Store.OAuthPut(oauthMetaKind, digest(id), D{"refused": true}, 60)
		}
		return nil
	}
	// The consent page names the client by what it calls itself and the
	// host that vouches for it: a name alone could be anyone's.
	c := D{"client_id": id, "client_name": str(doc["name"]) + " (" + mustParse(id).Hostname() + ")", "redirect_uris": redirects,
		"token_endpoint_auth_method": "none", "metadata_document": true, "fetched_at": time.Now().Unix()}
	// Kept past freshness for a sign-in that starts now: its state, consent
	// and code live up to 17 minutes. A client already kept for its grants
	// keeps that lifetime.
	ttl := opMetaTTL + 1800
	if rows := o.Store.Rows("SELECT expires FROM oauth WHERE kind=? AND id=?", oauthMetaKind, digest(id)); len(rows) > 0 {
		if exp := int64(num(rows[0]["expires"])); exp == 0 {
			ttl = 0
		} else {
			ttl = max(ttl, int(exp-time.Now().Unix()))
		}
	}
	o.Store.OAuthPut(oauthMetaKind, digest(id), c, ttl)
	return c
}

// mayFetch spends one of the minute's document fetches, while the cache
// has room.
func (o *OAuth) mayFetch() bool {
	if integer(o.Store.Rows("SELECT count(*) AS n FROM oauth WHERE kind=?", oauthMetaKind)[0]["n"]) >= maxClients {
		return false
	}
	o.fetchMu.Lock()
	defer o.fetchMu.Unlock()
	if m := time.Now().Unix() / 60; m != o.fetchMinute {
		o.fetchMinute, o.fetchesThisMinute = m, 0
	}
	o.fetchesThisMinute++
	return o.fetchesThisMinute <= opMetaFetchesPerMinute
}

// keepMetadataClient keeps a document's client that reached a token for
// as long as its grants may live: a registration's lifetime, and with no
// end for an offline grant, whose refresh token may have none.
func keepMetadataClient(tx *Store, client D, offline bool) {
	ttl := clientTTL
	if offline {
		ttl = 0
	}
	tx.OAuthPut(oauthMetaKind, digest(str(client["client_id"])), client, ttl)
}

// documentRedirect says whether a sign-in may return to redirect for a
// document's client: one of its listed redirects exactly, or, for a
// loopback one, the same address on any port, since a native client takes
// whichever port is free (RFC 8252 section 7.3; Claude Code lists
// http://localhost/callback). The code stays bound to the exact redirect
// the sign-in named.
func documentRedirect(client D, redirect string) bool {
	if contains(client["redirect_uris"], redirect) {
		return true
	}
	if client["metadata_document"] != true || !loopbackRedirect(redirect) {
		return false
	}
	r := mustParse(redirect)
	if p := r.Port(); p == "" || !matches(`^[0-9]+$`, p) || integer(p) < 1 || integer(p) > 65535 || r.RawQuery != "" {
		return false
	}
	for _, listed := range stringList(client["redirect_uris"]) {
		l := mustParse(listed)
		if loopbackRedirect(listed) && l.Hostname() == r.Hostname() && l.EscapedPath() == r.EscapedPath() && l.RawQuery == "" {
			return true
		}
	}
	return false
}
