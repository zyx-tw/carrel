package carrel

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// carrel -root-password and -invite-account write the database the service
// is writing. Each transaction reads before it writes, so it takes the write
// lock when it starts: a commit in between would fail it at once (#1807).
func TestOneShotCommandsWriteBesideTheService(t *testing.T) {
	path := filepath.Join(t.TempDir(), "carrel.db")
	service, err := OpenStore(path)
	must(err)
	defer service.DB.Close()
	stop, done := make(chan struct{}), make(chan any, 1)
	go func() {
		defer func() { done <- recover() }()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			service.Transaction(func(tx *Store) {
				tx.SiteGet("test_writer", "n")
				tx.SitePut("test_writer", "n", D{"n": i})
			})
			// SQLite's lock is not fair: leave the other side a turn.
			time.Sleep(100 * time.Microsecond)
		}
	}()
	command, err := OpenStore(path)
	must(err)
	defer command.DB.Close()
	cfg := Config{Origin: "https://carrel.example"}
	hash := "$6$saltstring$svn8UoSVapNtMuq1ukKS4tPQd8iKwSMHWjl/O817G3uBnIFNjnQJuesI68u4OTLiBFdcbYEdFCoEOfaS35inz1"
	for range 200 {
		if _, err := SetRootPassword(command, cfg, hash, true); err != nil {
			t.Fatal(err)
		}
		if _, err := InviteAccount(command, cfg, "alice", true); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if r := <-done; r != nil {
		t.Fatalf("the service's write failed: %v", r)
	}
}

// When the lock does not come free, the commands say so instead of a panic.
func TestOneShotCommandsReportALockedDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "carrel.db")
	service, err := OpenStore(path)
	must(err)
	defer service.DB.Close()
	command, err := OpenStore(path)
	must(err)
	defer command.DB.Close()
	command.Exec("PRAGMA busy_timeout=20")
	cfg := Config{Origin: "https://carrel.example"}
	service.Transaction(func(tx *Store) {
		tx.SitePut("test_writer", "n", D{})
		_, err = SetRootPassword(command, cfg, "a long enough password", false)
		if err == nil || !strings.Contains(err.Error(), "database is locked") {
			t.Errorf("root password: %v", err)
		}
		_, err = InviteAccount(command, cfg, "alice", true)
		if err == nil || !strings.Contains(err.Error(), "database is locked") {
			t.Errorf("invite: %v", err)
		}
	})
}
