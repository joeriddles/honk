package main

import (
	"os"
	"testing"
)

// The test writes to the login keychain, so it runs only on request:
// HONK_KEYCHAIN_TEST=1 go test -run Keychain
func TestKeychainKeepsTheContract(t *testing.T) {
	if os.Getenv("HONK_KEYCHAIN_TEST") == "" {
		t.Skip("set HONK_KEYCHAIN_TEST=1 to use the login keychain")
	}
	k := keychain{service: "dev.joeriddles.honk.test", account: "contract-test"}
	t.Cleanup(func() { k.Delete() })
	checkCredStore(t, k)
}
