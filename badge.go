package main

import _ "embed"

// Regenerate with node tools/icons.mjs. macOS tints the template PNGs.
//
//go:embed icons/tray.png
var trayIcon []byte

//go:embed icons/color.png
var colorIcon []byte

//go:embed icons/update.png
var updateIcon []byte

//go:embed icons/update-item.png
var updateItemIcon []byte

//go:embed icons/warning.png
var warningIcon []byte
