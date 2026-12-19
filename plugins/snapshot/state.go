package snapshot

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// run is one operation under its idempotency key, as the state directory
// keeps it. It is written before the request that starts the PVE task, and
// again with the task's UPID, so a plugin that restarts finds the task
// again, or learns that it never started.
type run struct {
	Key       string `json:"key"`
	Operation string `json:"operation"`
	Kind      string `json:"kind"`
	VMID      int    `json:"vmid"`
	Name      string `json:"name"`
	// SentAt is when the start request was about to go, in Unix seconds.
	SentAt int64  `json:"sent_at"`
	UPID   string `json:"upid,omitempty"`
	// Before are the tasks of the same type on the guest that were there
	// before the request: none of them is the run's.
	Before []string `json:"before,omitempty"`
	// Ambiguous: more than one task could be the run's; a person must look.
	Ambiguous bool `json:"ambiguous,omitempty"`
	// Done runs keep their outcome: a later call answers the same.
	Done      bool   `json:"done,omitempty"`
	State     string `json:"state,omitempty"`
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
}

// store keeps the runs in $STATE_DIRECTORY.
type store = pluginstate.Runs[run]
