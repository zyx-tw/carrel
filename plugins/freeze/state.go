package freeze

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
	// Phase is where a freeze stands: backup, verify, destroy, or remove
	// while the backup of a freeze that failed is removed.
	Phase   string `json:"phase,omitempty"`
	Storage string `json:"storage,omitempty"`
	// Target is the guest storage a restore puts the disks on.
	Target string `json:"target,omitempty"`
	// Note names the backup this run made; PVE keeps it as the backup's notes.
	Note string `json:"note,omitempty"`
	// VerifyBy is when the wait for the backup's verification ends, in Unix seconds.
	VerifyBy int64 `json:"verify_by,omitempty"`
	// Unverified says that the storage gives its backups no verification
	// state, as the node listed it when the run began. A run saved without
	// it waits for the verification, as every run did before (#992).
	Unverified bool `json:"unverified,omitempty"`
	// Digest and Started prove the machine is what the backup holds: its
	// config digest and its newest start, taken before the backup was sent.
	Digest  string `json:"digest,omitempty"`
	Started int64  `json:"started,omitempty"`
	Volid   string `json:"volid,omitempty"`
	// Kept: the removal failed after the backup, which is kept as the only
	// whole copy; the failure names it in error_details.
	Kept bool  `json:"kept,omitempty"`
	Size int64 `json:"size,omitempty"`
	// Discard says that a delete found a cut-off restore to remove first.
	Discard bool `json:"discard,omitempty"`
	// Cancelled says that a cancel stopped the restore, or the freeze.
	Cancelled bool `json:"cancelled,omitempty"`
	// Unprotected says that the removal followed in UPID lifted the backup's
	// protection: a removal that fails puts it back.
	Unprotected bool `json:"unprotected,omitempty"`
	// Result is the JSON result a thaw or a delete ended with.
	Result    string `json:"result,omitempty"`
	Done      bool   `json:"done,omitempty"`
	State     string `json:"state,omitempty"`
	Error     string `json:"error,omitempty"`
	ErrorCode string `json:"error_code,omitempty"`
}

// store keeps the runs in $STATE_DIRECTORY.
type store = pluginstate.Runs[run]
