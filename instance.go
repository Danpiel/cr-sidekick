package main

import (
	"errors"
	"path/filepath"
	"time"

	"github.com/Danpiel/cr-sidekick/internal/store"
)

var errAlreadyRunning = errors.New("CR Sidekick is already running")

func acquireInstanceWithWait(path string, wait bool) (instanceLock, error) {
	for {
		lock, err := acquireInstance(path)
		if !errors.Is(err, errAlreadyRunning) || !wait {
			return lock, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// quitWait is how long -quit waits for the running Sidekick to be gone.
const quitWait = 15 * time.Second

// quitInstance asks the running Sidekick to quit and waits until it has, at most wait. None running is fine.
func quitInstance(wait time.Duration) error {
	deadline := time.Now().Add(wait)
	for asked := false; ; {
		dir, err := store.Dir()
		if err != nil {
			return err
		}
		lock, err := acquireInstance(filepath.Join(dir, "sidekick.lock"))
		if err == nil {
			return lock.Close()
		}
		if !errors.Is(err, errAlreadyRunning) {
			return err
		}
		if !asked {
			if !signalInstance(instanceQuit) {
				return errors.New("the running Sidekick cannot be asked to quit")
			}
			asked = true
		}
		if time.Now().After(deadline) {
			return errors.New("the running Sidekick did not quit in time")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type instanceLock interface {
	Close() error
}
