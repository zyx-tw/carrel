package carrel

import (
	"encoding/base64"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// wholeKey reports whether line is a type and the base64 of one complete
// public key of that type. A key that was cut short still looks like base64,
// but pct refuses it when the machine is created, long after it was saved
// (#1770).
func wholeKey(line string) bool {
	f := strings.Fields(line)
	if len(f) < 2 {
		return false
	}
	blob, err := base64.StdEncoding.DecodeString(f[1])
	if err != nil {
		return false
	}
	key, err := ssh.ParsePublicKey(blob)
	return err == nil && key.Type() == f[0]
}

// keyName is how a message points at one key: its type and its comment, or
// the end of its base64 when it has no comment.
func keyName(line string) string {
	f := strings.Fields(line)
	if len(f) == 2 {
		return f[0] + " ending in " + f[1][max(0, len(f[1])-8):]
	}
	name := line
	if len(f) > 2 {
		name = f[0] + " " + strings.Join(f[2:], " ")
	}
	if r := []rune(name); len(r) > 80 {
		return string(r[:80]) + "..."
	}
	return name
}

// requireWholeKeys refuses keys of which one is not complete, and names it.
func requireWholeKeys(keys []any) {
	for _, k := range keys {
		if !wholeKey(str(k)) {
			failSaying("invalid", "", "The SSH key {key} is not a whole public key; copy the full line of the .pub file again", D{"key": fmt.Sprintf("%q", keyName(str(k)))}, D{"recovery": "revise_request"})
		}
	}
}

// requireWholeSavedKeys is requireWholeKeys for keys the caller did not send
// but the tenant saved: it says which saved key to replace.
func requireWholeSavedKeys(keys []sshKey) {
	for _, k := range keys {
		if !wholeKey(k.Key) {
			failSaying("invalid", "", "The saved SSH key {id} ({key}) is not a whole public key; remove it with ssh_key_delete and save it again", D{"id": k.ID, "key": fmt.Sprintf("%q", keyName(k.Key))}, D{"recovery": "resolve_prerequisite", "ssh_key_id": k.ID})
		}
	}
}
