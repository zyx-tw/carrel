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
// one its metadata document describes. nil when there is none. Only the
// authorize step fetches (fetch); the token and revocation endpoints, which
// anyone may call, read the cache, as the local issuer does.
func (o *OAuth) oauthClient(ctx context.Context, id string, fetch bool) D {
	if c := o.Store.OAuthGet("client", id); c != nil {
		return c
	}
	if metadataURLFault(id) != "" {
		return nil
	}
	if c := o.Store.OAuthGet(oauthMetaKind, digest(id)); c != nil {
		if boolean(c["refused"]) {
			return nil
		}
		return c
	}
	if !fetch || !o.mayFetch() {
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
			if o.registrable(u) {
				redirects = append(redirects, u)
			}
		}
		if len(redirects) == 0 {
			err = errors.New("no redirect URI is one /oauth accepts")
		}
	}
	if err != nil {
		slog.Warn("client_metadata_refused", "client_id", id, "error", err.Error())
		o.Store.OAuthPut(oauthMetaKind, digest(id), D{"refused": true}, 60)
		return nil
	}
	// The consent page names the client by what it calls itself and the
	// host that vouches for it: a name alone could be anyone's.
	c := D{"client_id": id, "client_name": str(doc["name"]) + " (" + mustParse(id).Hostname() + ")", "redirect_uris": redirects,
		"token_endpoint_auth_method": "none", "metadata_document": true}
	o.Store.OAuthPut(oauthMetaKind, digest(id), c, opMetaTTL)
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
// as long as a registration would be kept, so a refresh fetches nothing.
func keepMetadataClient(tx *Store, client D, offline bool) {
	ttl := clientTTL
	if offline {
		ttl = opDynamicLongTTL
	}
	tx.OAuthPut(oauthMetaKind, digest(str(client["client_id"])), client, ttl)
}
