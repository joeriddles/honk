package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// vapidSubject is the sub claim of each VAPID token. Apple refuses a token
// without a valid sub. It is the Pages URL, so no email leaves the Mac.
const vapidSubject = "https://joeriddles.github.io/honk/"

// secret is key material. It shows as [redacted] in fmt, slog and JSON, so
// no log handler can show it. Only devices.json holds the bytes, through
// diskFile.
type secret []byte

func (secret) Format(f fmt.State, _ rune)   { fmt.Fprint(f, "[redacted]") }
func (secret) LogValue() slog.Value         { return slog.StringValue("[redacted]") }
func (secret) MarshalJSON() ([]byte, error) { return []byte(`"[redacted]"`), nil }

// VAPID is the Mac's P-256 Web Push key pair. Public is base64url without
// padding, the form PushManager.subscribe takes. Private is the raw scalar.
type VAPID struct {
	Public  string `json:"public"`
	Private secret `json:"private"`
}

func (v VAPID) valid() bool {
	pub, err := base64.RawURLEncoding.DecodeString(v.Public)
	return err == nil && len(pub) == 65 && len(v.Private) == 32
}

// PrivateKey gives the private key as base64url for webpush-go.
func (v VAPID) PrivateKey() string { return base64.RawURLEncoding.EncodeToString(v.Private) }

func newVAPID() (VAPID, error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return VAPID{}, err
	}
	return VAPID{
		Public:  base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()),
		Private: k.Bytes(),
	}, nil
}

// PushSubscription is what PushManager.subscribe gives the PWA.
type PushSubscription struct {
	Endpoint string `json:"endpoint"`
	P256dh   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

// Device is one paired phone.
type Device struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	PairedAt time.Time        `json:"paired_at"`
	Key      secret           `json:"key"` // AES-256-GCM, for NATS messages
	Subject  string           `json:"subject"`
	Push     PushSubscription `json:"push"`

	// NeedsRepair is set when the push service says the subscription is
	// gone. honk sends no more pushes to the device until it pairs again.
	NeedsRepair bool `json:"needs_repair,omitempty"`
}

type devicesFile struct {
	VAPID   *VAPID
	Devices []Device
}

// diskFile is the form of devicesFile in devices.json, with the keys as
// base64 []byte in place of secret.
type diskFile struct {
	VAPID   *diskVAPID   `json:"vapid,omitempty"`
	Devices []diskDevice `json:"devices"`
}

type diskVAPID struct {
	Public  string `json:"public"`
	Private []byte `json:"private"`
}

type diskDevice struct {
	ID       string           `json:"id"`
	Name     string           `json:"name"`
	PairedAt time.Time        `json:"paired_at"`
	Key      []byte           `json:"key"`
	Subject  string           `json:"subject"`
	Push     PushSubscription `json:"push"`

	NeedsRepair bool `json:"needs_repair,omitempty"`
}

func (f devicesFile) disk() diskFile {
	d := diskFile{Devices: []diskDevice{}}
	if f.VAPID != nil {
		d.VAPID = &diskVAPID{Public: f.VAPID.Public, Private: f.VAPID.Private}
	}
	for _, x := range f.Devices {
		d.Devices = append(d.Devices, diskDevice{x.ID, x.Name, x.PairedAt, x.Key, x.Subject, x.Push, x.NeedsRepair})
	}
	return d
}

func (d diskFile) mem() devicesFile {
	var f devicesFile
	if d.VAPID != nil {
		f.VAPID = &VAPID{Public: d.VAPID.Public, Private: d.VAPID.Private}
	}
	for _, x := range d.Devices {
		f.Devices = append(f.Devices, Device{x.ID, x.Name, x.PairedAt, x.Key, x.Subject, x.Push, x.NeedsRepair})
	}
	return f
}

// deviceStore keeps the push secrets in devices.json, apart from
// config.json. A file that honk cannot parse stays as it is: a new VAPID key
// would break every subscription.
type deviceStore struct {
	path string
	mu   sync.Mutex
}

func newDeviceStore(path string) *deviceStore { return &deviceStore{path: path} }

func devicesPath() string { return filepath.Join(stateDir(), "devices.json") }

func (s *deviceStore) load() (devicesFile, error) {
	var f devicesFile
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	var d diskFile
	err = json.Unmarshal(raw, &d)
	f = d.mem()
	if err == nil && f.VAPID != nil && !f.VAPID.valid() {
		err = errors.New("the VAPID key has the wrong size")
	}
	if err != nil {
		err = fmt.Errorf("read %s: %w", s.path, err)
		slog.Warn("devices file is bad, no phone is paired", "err", err)
		return devicesFile{}, err
	}
	return f, nil
}

func (s *deviceStore) save(f devicesFile) error {
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(f.disk(), "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".devices-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// VAPID gives the Mac's key pair. The first call makes it and saves it.
// honk never rotates it, since a new key breaks every subscription.
func (s *deviceStore) VAPID() (VAPID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return VAPID{}, err
	}
	if f.VAPID != nil {
		return *f.VAPID, nil
	}
	v, err := newVAPID()
	if err != nil {
		return VAPID{}, err
	}
	f.VAPID = &v
	if err := s.save(f); err != nil {
		return VAPID{}, err
	}
	return v, nil
}

// List gives the paired devices. A bad file gives none, and the error.
func (s *deviceStore) List() ([]Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	return f.Devices, err
}

// Add saves d. A device with the same ID is replaced.
func (s *deviceStore) Add(d Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return err
	}
	f.Devices = slices.DeleteFunc(f.Devices, func(o Device) bool { return o.ID == d.ID })
	f.Devices = append(f.Devices, d)
	return s.save(f)
}

// Remove deletes the device with this ID and reports if there was one.
func (s *deviceStore) Remove(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return false, err
	}
	n := len(f.Devices)
	f.Devices = slices.DeleteFunc(f.Devices, func(o Device) bool { return o.ID == id })
	if len(f.Devices) == n {
		return false, nil
	}
	return true, s.save(f)
}

// MarkNeedsRepair flags the device whose push subscription is gone. It
// reports if the flag changed.
func (s *deviceStore) MarkNeedsRepair(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(f.Devices, func(o Device) bool { return o.ID == id })
	if i < 0 || f.Devices[i].NeedsRepair {
		return false, nil
	}
	f.Devices[i].NeedsRepair = true
	return true, s.save(f)
}

// UpdatePush replaces the push subscription of a device and clears
// NeedsRepair. It reports if the device exists.
func (s *deviceStore) UpdatePush(id string, sub PushSubscription) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil {
		return false, err
	}
	i := slices.IndexFunc(f.Devices, func(o Device) bool { return o.ID == id })
	if i < 0 {
		return false, nil
	}
	f.Devices[i].Push = sub
	f.Devices[i].NeedsRepair = false
	return true, s.save(f)
}

// newDeviceKey makes a random AES-256 key for one device.
func newDeviceKey() secret { return randomBytes(32) }

// newDeviceID makes a random ID for one device.
func newDeviceID() string { return base64.RawURLEncoding.EncodeToString(randomBytes(12)) }

// randomBytes cannot fail: crypto/rand.Read crashes the program first.
func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

const nonceSize = 12

// seal encrypts msg with AES-256-GCM. The box is nonce || ciphertext || tag.
// web/src/crypto/seal.ts uses the same layout.
func seal(key, msg []byte) ([]byte, error) {
	return sealNonce(key, randomBytes(nonceSize), msg)
}

func sealNonce(key, nonce, msg []byte) ([]byte, error) {
	g, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	return g.Seal(slices.Clip(nonce), nonce, msg, nil), nil
}

// open decrypts a box from seal. It fails if the box was changed or the key
// is wrong.
func open(key, box []byte) ([]byte, error) {
	g, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(box) < nonceSize+g.Overhead() {
		return nil, errors.New("box too short")
	}
	return g.Open(nil, box[:nonceSize], box[nonceSize:], nil)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("key is %d bytes, want 32", len(key))
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}
