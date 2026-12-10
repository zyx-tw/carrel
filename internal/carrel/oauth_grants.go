package carrel

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
)

// Carrel-owned refresh tokens (#1664). An MCP client gets a refresh token
// Carrel made, never the issuer's: the issuer's stays in the oauth table,
// sealed under a key only the client's token gives. So the token works at
// Carrel's /oauth/token alone, where the client's secret is checked, and a
// stolen copy of the table opens nothing. The sign-in itself uses Carrel's
// own PKCE verifier upstream, derived from the browser's sign-in cookie,
// and the client gets a Carrel code with the issuer's sealed under it, so
// no row holds the issuer's code beside what redeems it.
//
// A refresh token issued before this is the issuer's own, kept as a
// "refresh" row: it is accepted once and comes back as a Carrel token.

// grantKind is the oauth row of a Carrel-owned refresh token, by its digest.
const grantKind = "grant"

// grantAEAD is the cipher that seals a grant's upstream token. Its key comes
// from the Carrel token, which the oauth table never holds: the row's id is
// the token's plain digest, the key a digest under another label.
func grantAEAD(token string) cipher.AEAD {
	key := sha256.Sum256([]byte("carrel oauth grant v1\x00" + token))
	block, err := aes.NewCipher(key[:])
	must(err)
	aead, err := cipher.NewGCM(block)
	must(err)
	return aead
}

// sealGrant seals the upstream refresh token under the Carrel token.
func sealGrant(token, upstream string) string {
	aead := grantAEAD(token)
	nonce := make([]byte, aead.NonceSize())
	_, err := io.ReadFull(rand.Reader, nonce)
	must(err)
	return base64.StdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(upstream), nil))
}

// openGrant opens a sealed upstream token, or reports that it cannot.
func openGrant(token, sealed string) (string, bool) {
	aead := grantAEAD(token)
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < aead.NonceSize() {
		return "", false
	}
	plain, err := aead.Open(nil, raw[:aead.NonceSize()], raw[aead.NonceSize():], nil)
	if err != nil {
		return "", false
	}
	return string(plain), true
}

// issueGrant keeps the upstream refresh token for client cid and returns
// the Carrel token that stands for it.
func issueGrant(tx *Store, cid, upstream string, offline bool, ttl int) string {
	token := random(48)
	tx.OAuthPut(grantKind, digest(token), D{"client": cid, "offline": offline, "sealed": sealGrant(token, upstream)}, ttl)
	return token
}

// refreshGrant finds the row behind a refresh token a client presents: a
// Carrel grant, with the upstream token it stands for, or a token issued
// before grants, which is the upstream token itself. kind is "" when there
// is none.
func (o *OAuth) refreshGrant(token string) (kind string, row D, upstream string) {
	if row = o.Store.OAuthGet(grantKind, digest(token)); row != nil {
		up, ok := openGrant(token, str(row["sealed"]))
		if !ok {
			return "", nil, ""
		}
		return grantKind, row, up
	}
	if row = o.Store.OAuthGet("refresh", digest(token)); row != nil {
		return "refresh", row, token
	}
	return "", nil, ""
}

// upstreamVerifier is the PKCE verifier Carrel sends the issuer for an MCP
// sign-in: derived from the browser's sign-in cookie, which the database
// holds only as a digest, so no row both names the issuer's code and
// redeems it (#1664).
func upstreamVerifier(cookie string) string {
	return challenge("carrel upstream pkce v1\x00" + cookie)
}
