package main

import "errors"

// credStore keeps the NATS creds file. The creds hold a private key, so
// they never go in config.json or devices.json.
type credStore interface {
	Load() ([]byte, error) // errNoCreds when nothing is saved
	Save(creds []byte) error
	Delete() error // not an error when nothing is saved
}

var errNoCreds = errors.New("no NATS creds saved")

const (
	keychainService = "dev.joeriddles.honk"
	keychainAccount = "nats-creds"
)
