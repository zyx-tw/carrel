package carrel

import (
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"hash"
	"strconv"
	"strings"
)

// The root account (#1622) may hold the root password's crypt hash, as an
// agent-mode install gives it (root_password_hash): SHA-crypt, $6$ for
// SHA-512 and $5$ for SHA-256, as Ulrich Drepper specified it and as
// glibc's crypt and openssl passwd -6 write it.

const (
	shaCryptAlphabet      = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	shaCryptDefaultRounds = 5000
	shaCryptMinRounds     = 1000
	shaCryptMaxRounds     = 999999999
)

// shaCryptOrder is the order SHA-crypt puts the digest's bytes in, 3 at a time.
var shaCryptOrder = map[string][]int{
	"5": {0, 10, 20, 21, 1, 11, 12, 22, 2, 3, 13, 23, 24, 4, 14, 15, 25, 5, 6, 16, 26, 27, 7, 17, 18, 28, 8, 9, 19, 29, -1, 31, 30},
	"6": {0, 21, 42, 22, 43, 1, 44, 2, 23, 3, 24, 45, 25, 46, 4, 47, 5, 26, 6, 27, 48, 28, 49, 7, 50, 8, 29, 9, 30, 51, 31, 52, 10,
		53, 11, 32, 12, 33, 54, 34, 55, 13, 56, 14, 35, 15, 36, 57, 37, 58, 16, 59, 17, 38, 18, 39, 60, 40, 61, 19, 62, 20, 41, -1, -1, 63},
}

// isShaCrypt says whether hash is a SHA-crypt string this file checks.
func isShaCrypt(h string) bool {
	_, _, _, _, ok := parseShaCrypt(h)
	return ok
}

func parseShaCrypt(h string) (id string, rounds int, explicit bool, salt string, ok bool) {
	parts := strings.Split(h, "$")
	if len(parts) < 4 || parts[0] != "" || (parts[1] != "5" && parts[1] != "6") {
		return "", 0, false, "", false
	}
	id, rest := parts[1], parts[2:]
	rounds = shaCryptDefaultRounds
	if strings.HasPrefix(rest[0], "rounds=") {
		n, err := strconv.Atoi(strings.TrimPrefix(rest[0], "rounds="))
		if err != nil || n < shaCryptMinRounds || n > shaCryptMaxRounds || len(rest) != 3 {
			return "", 0, false, "", false
		}
		rounds, explicit, rest = n, true, rest[1:]
	}
	if len(rest) != 2 || len(rest[0]) > 16 {
		return "", 0, false, "", false
	}
	want := map[string]int{"5": 43, "6": 86}[id]
	if len(rest[1]) != want || strings.Trim(rest[1], shaCryptAlphabet) != "" || strings.Trim(rest[0], shaCryptAlphabet) != "" {
		return "", 0, false, "", false
	}
	return id, rounds, explicit, rest[0], true
}

// shaCrypt is the crypt string of pw with the id, rounds and salt of h.
func shaCrypt(id string, rounds int, explicit bool, salt string, pw []byte) string {
	newHash := map[string]func() hash.Hash{"5": sha256.New, "6": sha512.New}[id]
	s := []byte(salt)
	b := newHash()
	b.Write(pw)
	b.Write(s)
	b.Write(pw)
	sumB := b.Sum(nil)
	size := len(sumB)
	a := newHash()
	a.Write(pw)
	a.Write(s)
	for n := len(pw); n > 0; n -= size {
		a.Write(sumB[:min(n, size)])
	}
	for n := len(pw); n > 0; n >>= 1 {
		if n&1 != 0 {
			a.Write(sumB)
		} else {
			a.Write(pw)
		}
	}
	sumA := a.Sum(nil)
	dp := newHash()
	for range len(pw) {
		dp.Write(pw)
	}
	p := repeatTo(dp.Sum(nil), len(pw))
	ds := newHash()
	for range 16 + int(sumA[0]) {
		ds.Write(s)
	}
	sb := repeatTo(ds.Sum(nil), len(s))
	c := sumA
	for i := range rounds {
		h := newHash()
		if i&1 != 0 {
			h.Write(p)
		} else {
			h.Write(c)
		}
		if i%3 != 0 {
			h.Write(sb)
		}
		if i%7 != 0 {
			h.Write(p)
		}
		if i&1 != 0 {
			h.Write(c)
		} else {
			h.Write(p)
		}
		c = h.Sum(nil)
	}
	var out strings.Builder
	out.WriteString("$" + id + "$")
	if explicit {
		out.WriteString("rounds=" + strconv.Itoa(rounds) + "$")
	}
	out.WriteString(salt + "$")
	order := shaCryptOrder[id]
	for i := 0; i < len(order); i += 3 {
		var v uint32
		chars := 4
		for j, k := range order[i:min(i+3, len(order))] {
			if k >= 0 {
				v |= uint32(c[k]) << (8 * (2 - j))
			}
		}
		// The tail: SHA-256 ends with 2 bytes (3 chars), SHA-512 with 1 (2 chars).
		if i+3 >= len(order) {
			if id == "5" {
				v, chars = uint32(c[31])<<8|uint32(c[30]), 3
			} else {
				v, chars = uint32(c[63]), 2
			}
		}
		for range chars {
			out.WriteByte(shaCryptAlphabet[v&0x3f])
			v >>= 6
		}
	}
	return out.String()
}

func repeatTo(block []byte, n int) []byte {
	out := make([]byte, 0, n)
	for len(out) < n {
		out = append(out, block[:min(len(block), n-len(out))]...)
	}
	return out
}

// checkShaCrypt reports whether pw matches the SHA-crypt string h.
func checkShaCrypt(h, pw string) bool {
	id, rounds, explicit, salt, ok := parseShaCrypt(h)
	if !ok || len(pw) > maxPassword {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(shaCrypt(id, rounds, explicit, salt, []byte(pw))), []byte(h)) == 1
}
