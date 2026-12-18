package carrel

import (
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// Account passwords (Carrel Auth, #1615): argon2id in the PHC string form,
// with its parameters, so a later release can raise them and rehash at the
// next sign-in. 19 MiB, 2 passes, 1 lane is OWASP's argon2id minimum.
const (
	passwordMemory  = 19 * 1024
	passwordTime    = 2
	passwordThreads = 1
	passwordKeyLen  = 32
	// minPassword and maxPassword bound what a person types; the upper bound
	// keeps one request from costing more than the hash.
	minPassword = 12
	maxPassword = 256
)

// passwordFault says what is wrong with a new password, or "": a sentence
// that passwordLimits fill.
func passwordFault(pw string) string {
	switch n := utf8.RuneCountInString(pw); {
	case n < minPassword:
		return "Use at least {min} characters."
	case len(pw) > maxPassword:
		return "Use at most {max} bytes."
	}
	return ""
}

// passwordLimits are the parts of passwordFault's sentences.
var passwordLimits = D{"min": minPassword, "max": maxPassword}

// hashPassword is the PHC string of pw with a fresh salt.
func hashPassword(pw string) string {
	salt := make([]byte, 16)
	_, err := io.ReadFull(randomSource, salt)
	must(err)
	key := argon2.IDKey([]byte(pw), salt, passwordTime, passwordMemory, passwordThreads, passwordKeyLen)
	enc := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, passwordMemory, passwordTime, passwordThreads, enc.EncodeToString(salt), enc.EncodeToString(key))
}

// checkPassword reports whether pw matches the PHC string. An empty or
// broken hash never matches, after the same work as a real one.
func checkPassword(hash, pw string) bool {
	if len(pw) > maxPassword {
		return false
	}
	// Only the root account holds a crypt hash: the one its install gave.
	if isShaCrypt(hash) {
		return checkShaCrypt(hash, pw)
	}
	var version, memory, passes int
	var threads uint8
	parts := strings.Split(hash, "$")
	ok := len(parts) == 6 && parts[1] == "argon2id"
	if ok {
		_, err1 := fmt.Sscanf(parts[2], "v=%d", &version)
		_, err2 := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &passes, &threads)
		ok = err1 == nil && err2 == nil && version == argon2.Version && memory > 0 && memory <= 1<<20 && passes > 0 && passes <= 10 && threads > 0
	}
	var salt, want []byte
	if ok {
		var err1, err2 error
		salt, err1 = base64.RawStdEncoding.DecodeString(parts[4])
		want, err2 = base64.RawStdEncoding.DecodeString(parts[5])
		ok = err1 == nil && err2 == nil && len(want) > 0
	}
	if !ok {
		// The same cost as a real check: a missing account takes as long.
		argon2.IDKey([]byte(pw), []byte("carrel-no-account"), passwordTime, passwordMemory, passwordThreads, passwordKeyLen)
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, uint32(passes), uint32(memory), threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}
