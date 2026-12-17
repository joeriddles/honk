//go:build natscreds

package main

import "embed"

// natscreds/honk.creds and natscreds/honk.url are not in git. See the README.
// honk.url may hold a second word, the WebSocket URL for phones.
//
//go:embed natscreds/honk.creds natscreds/honk.url
var natsFiles embed.FS

var builtinNATS = loadBuiltinNATS()

func loadBuiltinNATS() natsAccount {
	url, _ := natsFiles.ReadFile("natscreds/honk.url")
	creds, _ := natsFiles.ReadFile("natscreds/honk.creds")
	u, ws := parseNATSURL(string(url))
	return natsAccount{URL: u, WS: ws, Creds: creds}
}
