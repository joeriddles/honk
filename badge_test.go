package main

import (
	"bytes"
	"image/png"
	"os"
	"runtime"
	"testing"
)

func TestBadgeIcons(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS draws the badge")
	}
	goose, item := badgeIcons()
	for name, b := range map[string][]byte{"goose": goose, "item": item} {
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s := img.Bounds().Size(); s.X != 32 || s.Y != 32 {
			t.Errorf("%s is %v, want 32x32", name, s)
		}
		// HONK_BADGE_DIR=dir keeps the icons, to look at them.
		if dir := os.Getenv("HONK_BADGE_DIR"); dir != "" {
			os.WriteFile(dir+"/"+name+".png", b, 0o644)
		}
	}
}
