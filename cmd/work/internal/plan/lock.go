package plan

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// LockFile is the advisory lock beside a plan. It is kept after
// unlock: removing it would let a waiter lock an unlinked inode.
const LockFile = ".lock"

// LockTimeout bounds how long Lock waits for another holder.
// It is a var so tests can shorten it.
var LockTimeout = 5 * time.Second

// lockRetry is the sleep between attempts while the lock is held.
const lockRetry = 50 * time.Millisecond

// ErrLocked reports a plan whose lock another work command held past
// LockTimeout. Retrying later is the fix.
var ErrLocked = errors.New("locked by another work command; retry")

// Lock takes an exclusive advisory lock on dir's plan, held from a
// plan read through its write so concurrent work commands cannot lose
// each other's updates. It never creates .work: a dir without one has
// no plan to guard. The lock is per open file, so a second Lock on
// the same dir in this process contends like any other holder.
func Lock(dir string) (unlock func() error, err error) {
	root, rel, err := OpenUnder(dir, filepath.Join(dir, DirName, LockFile))
	if err != nil {
		return nil, fmt.Errorf("lock plan %s: %w", dir, err)
	}
	// The open file outlives the root.
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(rel, os.O_RDWR|os.O_CREATE, FileMode)
	if err != nil {
		return nil, fmt.Errorf("lock plan %s: %w", dir, err)
	}
	// Retry rather than block: the holder may be `work sync` waiting at
	// a y/N prompt, and an agent should get an error it can act on.
	deadline := time.Now().Add(LockTimeout)
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			_ = f.Close() // releases nothing: the lock was never taken
			return nil, fmt.Errorf("lock plan %s: %w", dir, err)
		}
		if time.Now().After(deadline) {
			_ = f.Close() // releases nothing: the lock was never taken
			return nil, fmt.Errorf("plan %s is %w", dir, ErrLocked)
		}
		time.Sleep(lockRetry)
	}
	return func() error {
		// Closing the only fd releases the flock.
		if err := f.Close(); err != nil {
			return fmt.Errorf("unlock plan %s: %w", dir, err)
		}
		return nil
	}, nil
}

// Dir returns the worktree or stub dir holding the plan at planPath.
func Dir(planPath string) string {
	return filepath.Dir(filepath.Dir(planPath))
}

// Update re-reads the plan at planPath under its lock, applies fn,
// and writes it back. Use it when the change was decided from an older
// read, so the write starts from what is on disk now.
func Update(planPath string, fn func(*Plan)) (err error) {
	unlock, err := Lock(Dir(planPath))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	p, err := Read(planPath)
	if err != nil {
		return err
	}
	fn(&p)
	return Write(p)
}
