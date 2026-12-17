//go:build natscreds

package main

import (
	"embed"
	"strings"
)

// natscreds/honk.creds and natscreds/honk.url are not in git. See the README.
//
//go:embed natscreds/honk.creds natscreds/honk.url
var natsFiles embed.FS

var builtinNATS = loadBuiltinNATS()

func loadBuiltinNATS() natsAccount {
	url, _ := natsFiles.ReadFile("natscreds/honk.url")
	creds, _ := natsFiles.ReadFile("natscreds/honk.creds")
	return natsAccount{URL: strings.TrimSpace(string(url)), Creds: creds}
}
