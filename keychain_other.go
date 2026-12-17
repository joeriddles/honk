//go:build !darwin

package main

import "errors"

type noStore struct{}

// newCredStore gives a store that cannot keep creds, since only macOS has a keychain.
func newCredStore() credStore { return noStore{} }

func (noStore) Load() ([]byte, error) { return nil, errNoCreds }
func (noStore) Save([]byte) error {
	return errors.New("honk keeps NATS creds in the macOS Keychain only")
}
func (noStore) Delete() error { return nil }
