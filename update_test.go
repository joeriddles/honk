package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAppBundle(t *testing.T) {
	for exe, want := range map[string]string{
		"/Applications/honk.app/Contents/MacOS/honk":          "/Applications/honk.app",
		"/Users/me/Applications/honk.app/Contents/MacOS/honk": "/Users/me/Applications/honk.app",
		"/Users/me/src/honk/honk":                             "",
		"/tmp/go-build/exe/honk":                              "",
	} {
		if got := appBundle(exe); got != want {
			t.Errorf("appBundle(%q) = %q, want %q", exe, got, want)
		}
	}
}

// fakeApp writes a small signed honk.app whose binary prints marker.
func fakeApp(t *testing.T, dir, marker string) string {
	t.Helper()
	app := filepath.Join(dir, "honk.app")
	if err := os.MkdirAll(filepath.Join(app, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleExecutable</key><string>honk</string>
<key>CFBundleIdentifier</key><string>dev.joeriddles.honk.test</string></dict></plist>`
	write(t, filepath.Join(app, "Contents", "Info.plist"), plist, 0o644)
	write(t, filepath.Join(app, "Contents", "MacOS", "honk"), "#!/bin/sh\necho "+marker+"\n", 0o755)
	if out, err := exec.Command("codesign", "--force", "--sign", "-", app).CombinedOutput(); err != nil {
		t.Fatalf("codesign: %v: %s", err, out)
	}
	return app
}

func write(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// releaseServer serves a latest release with tag and the zip of an app
// that prints marker. A non-empty digest replaces the true digest.
func releaseServer(t *testing.T, tag, marker, digest string) *httptest.Server {
	t.Helper()
	src := t.TempDir()
	app := fakeApp(t, src, marker)
	zip := filepath.Join(src, zipAsset)
	if out, err := exec.Command("ditto", "-c", "-k", "--keepParent", app, zip).CombinedOutput(); err != nil {
		t.Fatalf("ditto: %v: %s", err, out)
	}
	raw, err := os.ReadFile(zip)
	if err != nil {
		t.Fatal(err)
	}
	if digest == "" {
		sum := sha256.Sum256(raw)
		digest = "sha256:" + hex.EncodeToString(sum[:])
	}
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(release{Tag: tag, Assets: []releaseAsset{{Name: zipAsset, URL: srv.URL + "/zip", Digest: digest}}})
	})
	mux.HandleFunc("/zip", func(w http.ResponseWriter, r *http.Request) { w.Write(raw) })
	t.Cleanup(srv.Close)
	return srv
}

func testUpdater(t *testing.T, srv *httptest.Server, current string) (*Updater, string) {
	t.Helper()
	dir := t.TempDir()
	app := fakeApp(t, dir, "old")
	return &Updater{bundle: app, current: current, api: srv.URL + "/latest", http: srv.Client()}, dir
}

func runApp(t *testing.T, app string) string {
	t.Helper()
	out, err := exec.Command(filepath.Join(app, "Contents", "MacOS", "honk")).Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestUpdateStagesAndInstalls(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the updater uses ditto and codesign")
	}
	srv := releaseServer(t, "v1.1.0", "new", "")
	u, dir := testUpdater(t, srv, "v1.0.2")

	next, err := u.Check(context.Background())
	if err != nil || next != "v1.1.0" || u.Ready() != "v1.1.0" {
		t.Fatalf("Check = %q, %v; Ready = %q", next, err, u.Ready())
	}
	if got := runApp(t, u.bundle); got != "old\n" {
		t.Fatalf("before Install the app prints %q", got)
	}
	// A second check does not download the same release again.
	staged := u.staged
	if _, err := u.Check(context.Background()); err != nil || u.staged != staged {
		t.Fatalf("second Check: %v; staged %q, was %q", err, u.staged, staged)
	}

	ok, err := u.Install()
	if !ok || err != nil {
		t.Fatalf("Install = %v, %v", ok, err)
	}
	if got := runApp(t, u.bundle); got != "new\n" {
		t.Errorf("after Install the app prints %q", got)
	}
	if u.Ready() != "" || u.current != "v1.1.0" {
		t.Errorf("after Install: Ready %q, current %q", u.Ready(), u.current)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".honk-update-*"))
	if len(left) != 0 {
		t.Errorf("staging folders left: %v", left)
	}
	if ok, _ := u.Install(); ok {
		t.Error("a second Install installed again")
	}
}

func TestUpdateSkipsOlderRelease(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the updater uses ditto and codesign")
	}
	for _, tag := range []string{"v1.0.2", "v1.0.1", "nightly"} {
		srv := releaseServer(t, tag, "new", "")
		u, dir := testUpdater(t, srv, "v1.0.2")
		next, err := u.Check(context.Background())
		if next != "" || err != nil {
			t.Errorf("%s: Check = %q, %v", tag, next, err)
		}
		if left, _ := filepath.Glob(filepath.Join(dir, ".honk-update-*")); len(left) != 0 {
			t.Errorf("%s: staged %v", tag, left)
		}
	}
}

func TestUpdateRefusesBadDigest(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the updater uses ditto and codesign")
	}
	srv := releaseServer(t, "v1.1.0", "evil", "sha256:"+hex.EncodeToString(make([]byte, 32)))
	u, dir := testUpdater(t, srv, "v1.0.2")

	if _, err := u.Check(context.Background()); err == nil {
		t.Fatal("Check took a zip with the wrong digest")
	}
	if u.Ready() != "" || u.Pending() != "v1.1.0" {
		t.Errorf("Ready %q, Pending %q", u.Ready(), u.Pending())
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".honk-update-*")); len(left) != 0 {
		t.Errorf("staging folders left: %v", left)
	}
	if got := runApp(t, u.bundle); got != "old\n" {
		t.Errorf("the app prints %q", got)
	}
}
