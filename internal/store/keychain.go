package store

import (
	"errors"

	"github.com/zalando/go-keyring"
)

// The sign-ins live in the OS keychain under keyringService. Until 0.39.0 it was oldKeyringService: a sign-in found
// there moves over when it is read.
const (
	keyringService    = "cr-sidekick"
	oldKeyringService = "chronicle-sidekick"
)

// secret reads the entry of user, or keyring.ErrNotFound.
func secret(user string) (string, error) {
	value, err := keyring.Get(keyringService, user)
	if !errors.Is(err, keyring.ErrNotFound) {
		return value, err
	}
	value, err = keyring.Get(oldKeyringService, user)
	if err != nil {
		return "", err
	}
	// The old entry goes only once the new one is there; until then the sign-in is read from the old one.
	if keyring.Set(keyringService, user, value) == nil {
		_ = keyring.Delete(oldKeyringService, user)
	}
	return value, nil
}

func setSecret(user, value string) error {
	if err := keyring.Set(keyringService, user, value); err != nil {
		return err
	}
	_ = keyring.Delete(oldKeyringService, user)
	return nil
}

// deleteSecret removes the entry of user under both names; none is no error. The old one goes first: if the new one
// then stays, the sign-in is as it was, and a removed one never comes back from the old name.
func deleteSecret(user string) error {
	for _, service := range []string{oldKeyringService, keyringService} {
		if err := keyring.Delete(service, user); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return err
		}
	}
	return nil
}
