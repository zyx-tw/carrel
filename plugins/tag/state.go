package tag

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// run is one operation under its idempotency key, as the state directory
// keeps it. It is written before the request that changes the guest, and
// again with the outcome, so a plugin that restarts learns what the run did
// or finds that the guest never changed.
type run struct {
	Key         string `json:"key"`
	Operation   string `json:"operation"`
	Node        string `json:"node"`
	Kind        string `json:"kind"`
	VMID        int    `json:"vmid"`
	Name        string `json:"name"`
	Reservation string `json:"reservation,omitempty"`
	// SentAt is when the request was about to go, in Unix seconds.
	SentAt int64 `json:"sent_at"`
	// Done runs keep their outcome: a later call answers the same.
	Done         bool   `json:"done,omitempty"`
	State        string `json:"state,omitempty"`
	Message      string `json:"message,omitempty"`
	Result       string `json:"result,omitempty"`
	Error        string `json:"error,omitempty"`
	ErrorCode    string `json:"error_code,omitempty"`
	ErrorDetails string `json:"error_details,omitempty"`
}

// store keeps the runs in $STATE_DIRECTORY.
type store = pluginstate.Runs[run]
