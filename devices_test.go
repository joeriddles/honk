package main

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testDevices(t *testing.T) *deviceStore {
	return newDeviceStore(filepath.Join(t.TempDir(), "honk", "devices.json"))
}

func testDevice(id string) Device {
	return Device{
		ID:       id,
		Name:     "Test phone",
		PairedAt: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
		Key:      newDeviceKey(),
		Subject:  testAcct.deviceSubject(id),
		Push:     PushSubscription{Endpoint: "https://push.example.com/" + id, P256dh: "p256dh", Auth: "auth"},
	}
}

func TestSealVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/seal-vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct{ Key, Nonce, Plaintext, Box string }
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	key, _ := hex.DecodeString(v.Key)
	nonce, _ := hex.DecodeString(v.Nonce)
	box, err := sealNonce(key, nonce, []byte(v.Plaintext))
	if err != nil {
		t.Fatal(err)
	}
	if got := hex.EncodeToString(box); got != v.Box {
		t.Fatalf("box = %s, want %s", got, v.Box)
	}
	want, _ := hex.DecodeString(v.Box)
	msg, err := open(key, want)
	if err != nil || string(msg) != v.Plaintext {
		t.Fatalf("open = %q, %v", msg, err)
	}
}

func TestSealOpen(t *testing.T) {
	key := newDeviceKey()
	msg := []byte(`{"type":"list"}`)
	box, err := seal(key, msg)
	if err != nil {
		t.Fatal(err)
	}
	if len(box) != nonceSize+len(msg)+16 {
		t.Fatalf("box is %d bytes", len(box))
	}
	again, _ := seal(key, msg)
	if bytes.Equal(box[:nonceSize], again[:nonceSize]) {
		t.Fatal("two seals share a nonce")
	}
	got, err := open(key, box)
	if err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("open = %q, %v", got, err)
	}

	for i := range box {
		bad := bytes.Clone(box)
		bad[i] ^= 1
		if _, err := open(key, bad); err == nil {
			t.Fatalf("open took a box changed at byte %d", i)
		}
	}
	if _, err := open(newDeviceKey(), box); err == nil {
		t.Fatal("open took the wrong key")
	}
	if _, err := open(key, box[:nonceSize+15]); err == nil {
		t.Fatal("open took a short box")
	}
	if _, err := seal(key[:16], msg); err == nil {
		t.Fatal("seal took a 16-byte key")
	}
}

func TestDevicesRoundTrip(t *testing.T) {
	s := testDevices(t)
	if ds, err := s.List(); err != nil || len(ds) != 0 {
		t.Fatalf("empty store: %v, %v", ds, err)
	}
	a, b := testDevice("a"), testDevice("b")
	if err := s.Add(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(b); err != nil {
		t.Fatal(err)
	}
	a.Name = "Renamed"
	if err := s.Add(a); err != nil {
		t.Fatal(err)
	}

	ds, err := newDeviceStore(s.path).List()
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 2 || ds[0].ID != "b" || ds[1].Name != "Renamed" {
		t.Fatalf("devices = %v", ds)
	}
	got := ds[1]
	if !bytes.Equal(got.Key, a.Key) || got.Subject != a.Subject || got.Push != a.Push || !got.PairedAt.Equal(a.PairedAt) {
		t.Fatalf("device a = %v, want %v", got, a)
	}

	if ok, err := s.Remove("a"); !ok || err != nil {
		t.Fatalf("remove a: %v, %v", ok, err)
	}
	if ok, err := s.Remove("a"); ok || err != nil {
		t.Fatalf("remove a again: %v, %v", ok, err)
	}
	if ds, _ := s.List(); len(ds) != 1 || ds[0].ID != "b" {
		t.Fatalf("after remove: %v", ds)
	}
}

func TestDevicesFile(t *testing.T) {
	s := testDevices(t)
	if err := s.Add(testDevice("a")); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := before.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode = %v, want 0600", mode)
	}

	if err := s.Add(testDevice("b")); err != nil {
		t.Fatal(err)
	}
	after, _ := os.Stat(s.path)
	if os.SameFile(before, after) {
		t.Fatal("save wrote in place, want a new file renamed over the old")
	}
	if mode := after.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode = %v, want 0600", mode)
	}
	entries, _ := os.ReadDir(filepath.Dir(s.path))
	if len(entries) != 1 || entries[0].Name() != "devices.json" {
		t.Fatalf("dir holds %v, want only devices.json", entries)
	}
}

func TestDevicesBadFileStays(t *testing.T) {
	s := testDevices(t)
	os.MkdirAll(filepath.Dir(s.path), 0o700)
	bad := []byte(`{"vapid": {"public": "x", "private": "AAAA"}, "devices": [`)
	if err := os.WriteFile(s.path, bad, 0o600); err != nil {
		t.Fatal(err)
	}

	ds, err := s.List()
	if err == nil || len(ds) != 0 {
		t.Fatalf("list = %v, %v; want no devices and an error", ds, err)
	}
	if err := s.Add(testDevice("a")); err == nil {
		t.Fatal("add saved over a bad file")
	}
	if _, err := s.Remove("a"); err == nil {
		t.Fatal("remove saved over a bad file")
	}
	if _, err := s.VAPID(); err == nil {
		t.Fatal("VAPID saved over a bad file")
	}
	if got, _ := os.ReadFile(s.path); !bytes.Equal(got, bad) {
		t.Fatalf("file changed to %s", got)
	}
}

func TestVAPIDFirstUse(t *testing.T) {
	s := testDevices(t)
	v, err := s.VAPID()
	if err != nil {
		t.Fatal(err)
	}
	pub, err := base64.RawURLEncoding.DecodeString(v.Public)
	if err != nil || len(pub) != 65 || pub[0] != 4 {
		t.Fatalf("public key is not an uncompressed P-256 point: %d bytes, %v", len(pub), err)
	}
	if len(v.Private) != 32 {
		t.Fatalf("private key is %d bytes", len(v.Private))
	}
	if err := s.Add(testDevice("a")); err != nil {
		t.Fatal(err)
	}

	again, err := newDeviceStore(s.path).VAPID()
	if err != nil {
		t.Fatal(err)
	}
	if again.Public != v.Public || again.PrivateKey() != v.PrivateKey() {
		t.Fatal("second load made a new VAPID key")
	}
}

func TestSecretsDoNotPrint(t *testing.T) {
	d := testDevice("a")
	v, _ := newVAPID()
	key := base64.StdEncoding.EncodeToString(d.Key)
	priv := base64.StdEncoding.EncodeToString(v.Private)

	var log bytes.Buffer
	l := slog.New(slog.NewTextHandler(&log, nil))
	l.Info("device", "d", d, "key", d.Key, "vapid", v)
	j := slog.New(slog.NewJSONHandler(&log, nil))
	j.Info("device", "d", d, "devices", []Device{d}, "vapid", v)
	out := fmt.Sprintf("%v %+v %#v %s %x %v %+v %#v %s", d, d, d, d.Key, d.Key, v, v, v, log.String())
	for _, b := range [][]byte{d.Key, v.Private} {
		for _, s := range []string{string(b), hex.EncodeToString(b), fmt.Sprint([]byte(b))} {
			if strings.Contains(out, s) {
				t.Fatalf("key shows in %s", out)
			}
		}
	}
	if strings.Contains(out, key) || strings.Contains(out, priv) || strings.Contains(out, v.PrivateKey()) {
		t.Fatalf("key shows in %s", out)
	}
}

func TestBadVAPIDSizeIsBad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "devices.json")
	raw := []byte(`{"vapid":{"public":"AAAA","private":"AAAA"},"devices":[]}`)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s := newDeviceStore(path)
	if _, err := s.VAPID(); err == nil {
		t.Fatal("VAPID accepted a key of the wrong size")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, raw) {
		t.Fatal("the bad file changed")
	}
}
