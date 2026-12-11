package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"golang.org/x/mod/semver"
)

// version is the version of this build. The app task sets it with
// -ldflags "-X main.version=1.2.3". A build without it does not update.
var version = "dev"

const (
	releaseAPI  = "https://api.github.com/repos/joeriddles/honk/releases/latest"
	releasePage = "https://github.com/joeriddles/honk/releases/latest"
	zipAsset    = "honk.app.zip"
	maxZipBytes = 200 << 20
)

type release struct {
	Tag    string         `json:"tag_name"`
	Assets []releaseAsset `json:"assets"`
}

type releaseAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"` // "sha256:<hex>"
}

// Updater gets new releases of honk.app from GitHub. It downloads and
// checks a release in the background, and keeps it in a folder next to the
// app. Install swaps the two apps. The running process keeps its open
// binary, so the swap does not stop it.
type Updater struct {
	bundle  string // the running honk.app; empty when honk does not run from an app
	current string // "v1.2.3"
	api     string
	http    *http.Client

	mu      sync.Mutex
	staged  string // the folder that holds the new honk.app
	next    string // the version in staged
	pending string // a newer version that honk cannot install itself
}

// NewUpdater gives an updater for the running app. It returns nil for a dev
// build and for a binary outside an app bundle, such as `go run`.
func NewUpdater() *Updater {
	if runtime.GOOS != "darwin" || !semver.IsValid("v"+version) {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	bundle := appBundle(exe)
	if bundle == "" {
		return nil
	}
	u := &Updater{bundle: bundle, current: "v" + version, api: releaseAPI, http: &http.Client{Timeout: 5 * time.Minute}}
	u.cleanOld()
	return u
}

// appBundle gives the .app folder that holds the binary exe, or "".
func appBundle(exe string) string {
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	app := filepath.Dir(contents)
	if filepath.Base(macos) != "MacOS" || filepath.Base(contents) != "Contents" || filepath.Ext(app) != ".app" {
		return ""
	}
	return app
}

// cleanOld removes the folders of updates that an earlier run left.
func (u *Updater) cleanOld() {
	old, _ := filepath.Glob(filepath.Join(filepath.Dir(u.bundle), ".honk-update-*"))
	for _, d := range old {
		os.RemoveAll(d)
	}
}

// Ready gives the version that waits for a restart, or "".
func (u *Updater) Ready() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.next
}

// Pending gives a newer version that honk cannot install itself, or "".
func (u *Updater) Pending() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.pending
}

// Check gets the latest release. When it is newer than this build and not
// staged yet, Check downloads it, checks it and stages it. It gives the
// newer version, or "" when this build is the latest.
func (u *Updater) Check(ctx context.Context) (string, error) {
	rel, err := u.latest(ctx)
	if err != nil {
		return "", err
	}
	if !semver.IsValid(rel.Tag) || semver.Compare(rel.Tag, u.current) <= 0 {
		return "", nil
	}
	if u.Ready() == rel.Tag {
		return rel.Tag, nil
	}
	var asset *releaseAsset
	for i, a := range rel.Assets {
		if a.Name == zipAsset {
			asset = &rel.Assets[i]
		}
	}
	if asset == nil {
		return "", fmt.Errorf("release %s has no %s", rel.Tag, zipAsset)
	}
	dir, err := u.stage(ctx, *asset)
	if err != nil {
		// Usually the folder of the app is read-only. The menu then links to the release.
		u.mu.Lock()
		u.pending = rel.Tag
		u.mu.Unlock()
		return rel.Tag, err
	}
	u.mu.Lock()
	prev := u.staged
	u.staged, u.next, u.pending = dir, rel.Tag, ""
	u.mu.Unlock()
	if prev != "" {
		os.RemoveAll(prev)
	}
	slog.Info("update ready", "version", rel.Tag)
	return rel.Tag, nil
}

func (u *Updater) latest(ctx context.Context) (release, error) {
	var rel release
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.api, nil)
	if err != nil {
		return rel, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "honk")
	res, err := u.http.Do(req)
	if err != nil {
		return rel, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return rel, fmt.Errorf("latest release: %s", res.Status)
	}
	return rel, json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&rel)
}

// stage downloads the zip of the app, checks its SHA-256 against the digest
// that GitHub gives, and unzips it into a new folder next to the app. The
// folder is on the same volume as the app, so Install can rename it.
func (u *Updater) stage(ctx context.Context, a releaseAsset) (string, error) {
	want, ok := strings.CutPrefix(a.Digest, "sha256:")
	if !ok {
		return "", fmt.Errorf("%s has no sha256 digest", a.Name)
	}
	dir, err := os.MkdirTemp(filepath.Dir(u.bundle), ".honk-update-*")
	if err != nil {
		return "", err
	}
	ok = false
	defer func() {
		if !ok {
			os.RemoveAll(dir)
		}
	}()

	zip := filepath.Join(dir, zipAsset)
	if err := u.download(ctx, a.URL, zip, want); err != nil {
		return "", err
	}
	if out, err := exec.CommandContext(ctx, "ditto", "-x", "-k", zip, dir).CombinedOutput(); err != nil {
		return "", fmt.Errorf("unzip: %v: %s", err, out)
	}
	os.Remove(zip)
	app := filepath.Join(dir, "honk.app")
	if _, err := os.Stat(filepath.Join(app, "Contents", "MacOS", "honk")); err != nil {
		return "", fmt.Errorf("the zip has no honk.app: %w", err)
	}
	if out, err := exec.CommandContext(ctx, "codesign", "--verify", "--deep", "--strict", app).CombinedOutput(); err != nil {
		return "", fmt.Errorf("codesign: %v: %s", err, out)
	}
	ok = true
	return dir, nil
}

func (u *Updater) download(ctx context.Context, url, path, sha string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "honk")
	res, err := u.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, res.Status)
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, maxZipBytes))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, sha) {
		return fmt.Errorf("sha256 of %s is %s, not %s", url, got, sha)
	}
	return nil
}

// Install puts the staged app in the place of the running app. It returns
// false when no update waits. After a failure, Pending gives the version,
// so the menu links to the release.
func (u *Updater) Install() (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.staged == "" {
		return false, nil
	}
	if err := u.swap(); err != nil {
		u.staged, u.pending, u.next = "", u.next, ""
		return false, err
	}
	os.RemoveAll(u.staged)
	slog.Info("update installed", "from", u.current, "to", u.next)
	u.staged, u.current, u.next = "", u.next, ""
	return true, nil
}

// swap moves the running app into the staging folder and the new app into
// its place. When the second move fails, it moves the running app back.
func (u *Updater) swap() error {
	old := filepath.Join(u.staged, "old.app")
	if err := os.Rename(u.bundle, old); err != nil {
		os.RemoveAll(u.staged)
		return err
	}
	if err := os.Rename(filepath.Join(u.staged, "honk.app"), u.bundle); err != nil {
		if rerr := os.Rename(old, u.bundle); rerr != nil {
			// Keep the staging folder: it holds the only copy of the app.
			return errors.Join(err, rerr)
		}
		os.RemoveAll(u.staged)
		return err
	}
	return nil
}

// Relaunch starts a small shell that waits for this process to end, then
// opens the app again. The caller quits honk after the call. launchd
// adopts the shell when honk ends.
func (u *Updater) Relaunch() error {
	cmd := exec.Command("/bin/sh", "-c", `while kill -0 "$1" 2>/dev/null; do sleep 0.1; done; exec open "$2"`,
		"sh", fmt.Sprint(os.Getpid()), u.bundle)
	return cmd.Start()
}
