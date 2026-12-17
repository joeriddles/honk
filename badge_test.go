package main

import (
	"bytes"
	"image/png"
	"os"
	"testing"
)

func TestBadgeIcons(t *testing.T) {
	for name, b := range map[string][]byte{"tray": trayIcon, "warning": warningIcon, "update": updateIcon, "item": updateItemIcon, "color": colorIcon} {
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		want := 32
		if name == "color" {
			want = 64
		}
		if s := img.Bounds().Size(); s.X != want || s.Y != want {
			t.Errorf("%s is %v, want %dx%d", name, s, want, want)
		}
		// HONK_BADGE_DIR=dir keeps the icons, to look at them.
		if dir := os.Getenv("HONK_BADGE_DIR"); dir != "" {
			os.WriteFile(dir+"/"+name+".png", b, 0o644)
		}
	}
}
