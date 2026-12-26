package deploy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/polandy/fanin/internal/clock"
)

// LockFileName is the lock beside the record; it stays in the state directory after its release.
const LockFileName = "deploy.lock"

const (
	// lockMode is the permission of the lock file.
	lockMode = 0o600
	// lockLimit bounds the wait for the lock.
	lockLimit = 30 * time.Second
	// lockRetry is the pause between two attempts to take the lock.
	lockRetry = 100 * time.Millisecond
)

// ErrLocked is a record whose lock another process held for the whole wait.
var ErrLocked = errors.New("locked by another fanin")

// lockClock paces the wait for the lock; tests replace it.
var lockClock clock.Clock = clock.Real{}

// withLock runs fn while it holds the exclusive lock on the record in stateDir; it waits up to lockLimit for it.
func withLock(stateDir string, fn func() error) (err error) {
	if err := os.MkdirAll(stateDir, stateDirMode); err != nil {
		return fmt.Errorf("deploy: create %s: %w", stateDir, err)
	}
	path := filepath.Join(stateDir, LockFileName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, lockMode)
	if err != nil {
		return fmt.Errorf("deploy: open the lock %s: %w; fix the permissions of the state directory", path, err)
	}
	// Closing the file releases the lock.
	defer func() { err = errors.Join(err, f.Close()) }()

	deadline := lockClock.Now().Add(lockLimit)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return fn()
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("deploy: lock %s: %w; use a state directory whose file system supports flock", path, err)
		}
		if !lockClock.Now().Before(deadline) {
			return fmt.Errorf("deploy record %s is %w for %d s; run the command again", Path(stateDir), ErrLocked, lockLimit/time.Second)
		}
		<-lockClock.After(lockRetry)
	}
}

// update reads the record, applies change and writes the result, all under the lock; an error from change writes nothing.
func update(stateDir string, change func(*State) error) error {
	return withLock(stateDir, func() error {
		s, err := Read(stateDir)
		if err != nil {
			return err
		}
		if err := change(&s); err != nil {
			return err
		}
		return Write(stateDir, s)
	})
}
