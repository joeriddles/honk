//go:build !natscreds

package main

// Without the natscreds tag, honk has no NATS account and the link stays off.
var builtinNATS = natsAccount{}
