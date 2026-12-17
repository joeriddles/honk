package main

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// The pairing code is "honk1." + base64url(JSON), without padding.
// web/src/mobile/payload.ts reads it, and testdata/pairing-vector.json
// holds a sample that both sides test.
const pairCodePrefix = "honk1."

// pairPayload is the JSON in a pairing code. The field order matters for
// the shared test vector.
type pairPayload struct {
	V int    `json:"v"`
	U string `json:"u"` // NATS WebSocket URL
	S string `json:"s"` // pairing subject
	D string `json:"d"` // device id
	K string `json:"k"` // device key, base64url
	P string `json:"p"` // VAPID public key
}

func (p pairPayload) code() (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return pairCodePrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

const (
	pairWindow      = 2 * time.Minute
	pairConnectWait = 10 * time.Second
	maxDevices      = 10
	maxPairBody     = 4 << 10
)

// Pairing states. The page shows them.
const (
	pairIdle    = "idle"
	pairWaiting = "waiting"
	pairDone    = "done"
	pairExpired = "expired"
)

var (
	errNoAccount = errors.New("this build of honk has no NATS account, so it cannot pair a phone")
	errNoWS      = errors.New("honk cannot find the WebSocket address of its NATS account")
	errTooMany   = fmt.Errorf("%d phones are paired. Unpair one first", maxDevices)
)

// pairing is one run of the pairing window.
type pairing struct {
	gen     int
	state   string
	expires time.Time
	name    string // of the paired phone, when done
	unsub   func()
	timer   *time.Timer
}

// pairer runs the pairing of phones. Only one pairing runs at a time.
type pairer struct {
	link  *natsLink
	store *deviceStore
	// changed runs after the list of devices changes.
	changed func()

	window      time.Duration
	connectWait time.Duration
	now         func() time.Time

	startMu sync.Mutex // one Start at a time, since a start waits for the link
	mu      sync.Mutex
	gen     int
	cur     *pairing
}

func newPairer(link *natsLink, store *deviceStore, changed func()) *pairer {
	return &pairer{link: link, store: store, changed: changed, window: pairWindow, connectWait: pairConnectWait, now: time.Now}
}

// Start begins a new pairing and cancels the one that runs. It gives the
// code to show and the time the code ends.
func (p *pairer) Start() (string, time.Time, error) {
	acct := p.link.acct
	if !acct.ok() {
		return "", time.Time{}, errNoAccount
	}
	ws := acct.wsURL()
	if ws == "" {
		return "", time.Time{}, errNoWS
	}
	vapid, err := p.store.VAPID()
	if err != nil {
		return "", time.Time{}, err
	}
	devs, err := p.store.List()
	if err != nil {
		return "", time.Time{}, err
	}
	if len(devs) >= maxDevices {
		return "", time.Time{}, errTooMany
	}

	p.startMu.Lock()
	defer p.startMu.Unlock()
	p.mu.Lock()
	p.cancelLocked()
	p.mu.Unlock()

	p.link.SetPairing(true)
	if !p.waitConnected() {
		p.link.SetPairing(false)
		return "", time.Time{}, errors.New("honk cannot reach NATS")
	}

	key := newDeviceKey()
	payload := pairPayload{V: 1, U: ws, S: pairSubject(), D: newDeviceID(), K: base64.RawURLEncoding.EncodeToString(key), P: vapid.Public}
	code, err := payload.code()
	if err != nil {
		p.link.SetPairing(false)
		return "", time.Time{}, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.gen++
	cur := &pairing{gen: p.gen, state: pairWaiting, expires: p.now().Add(p.window)}
	unsub, err := p.link.Subscribe(payload.S, key, func(env Envelope, reply Reply) {
		p.receive(cur, payload.D, key, env, reply)
	})
	if err != nil {
		p.link.SetPairing(false)
		return "", time.Time{}, err
	}
	cur.unsub = unsub
	cur.timer = time.AfterFunc(p.window, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.cur == cur && cur.state == pairWaiting {
			p.finishLocked(pairExpired)
		}
	})
	p.cur = cur
	return code, cur.expires, nil
}

func (p *pairer) waitConnected() bool {
	deadline := time.Now().Add(p.connectWait)
	for !p.link.Connected() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
	return true
}

// cancelLocked drops the running pairing and keeps the link as it is.
func (p *pairer) cancelLocked() {
	if p.cur == nil {
		return
	}
	if p.cur.timer != nil {
		p.cur.timer.Stop()
	}
	if p.cur.unsub != nil {
		p.cur.unsub()
	}
	p.cur = nil
}

// finishLocked ends the window with state and lets the link close when no
// device is paired.
func (p *pairer) finishLocked(state string) {
	c := p.cur
	if c.timer != nil {
		c.timer.Stop()
	}
	if c.unsub != nil {
		c.unsub()
		c.unsub = nil
	}
	c.state = state
	p.link.SetPairing(false)
}

type pairRequest struct {
	Name string           `json:"name"`
	Push PushSubscription `json:"push"`
}

// receive handles one message that opened with the device key. A bad
// request gets pair.error, and the window stays open.
func (p *pairer) receive(c *pairing, id string, key []byte, env Envelope, reply Reply) {
	if env.Type != "pair" {
		return
	}
	var req pairRequest
	err := json.Unmarshal(env.Body, &req)
	if err == nil {
		req.Name, err = req.check()
	}
	if err != nil {
		slog.Info("pair request refused", "err", err)
		reply("pair.error", nil)
		return
	}

	p.mu.Lock()
	if p.cur != c || c.state != pairWaiting {
		p.mu.Unlock()
		return
	}
	err = p.save(Device{ID: id, Name: req.Name, PairedAt: p.now(), Key: key, Subject: deviceSubject(id), Push: req.Push})
	if err != nil {
		slog.Warn("save paired device", "err", err)
		p.mu.Unlock()
		reply("pair.error", nil)
		return
	}
	c.name = req.Name
	reply("pair.ok", nil)
	p.finishLocked(pairDone)
	p.mu.Unlock()
	slog.Info("phone paired", "name", req.Name)
	p.changed()
}

func (p *pairer) save(d Device) error {
	if err := p.store.Add(d); err != nil {
		return err
	}
	devs, err := p.store.List()
	if err != nil {
		return err
	}
	p.link.SetDevices(len(devs))
	return nil
}

// check validates the request and gives the name to store.
func (r pairRequest) check() (string, error) {
	u, err := url.Parse(r.Push.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(r.Push.Endpoint) > 2048 {
		return "", errors.New("bad push endpoint")
	}
	if !b64Size(r.Push.P256dh, 65) || !b64Size(r.Push.Auth, 16) {
		return "", errors.New("bad push keys")
	}
	name := strings.Map(func(c rune) rune {
		if unicode.IsControl(c) {
			return -1
		}
		return c
	}, r.Name)
	name = strings.TrimSpace(name)
	if name == "" {
		name = "Phone"
	}
	if utf8.RuneCountInString(name) > 64 {
		name = string([]rune(name)[:64])
	}
	return name, nil
}

func b64Size(s string, n int) bool {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
	return err == nil && len(b) == n
}

// Unpair removes a device and tells the link.
func (p *pairer) Unpair(id string) error {
	if err := p.unpair(id); err != nil {
		return err
	}
	p.changed()
	return nil
}

// unpair holds p.mu, as receive does, so a pairing that ends at the same
// time cannot leave the link with the wrong device count.
func (p *pairer) unpair(id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := p.store.Remove(id); err != nil {
		return err
	}
	devs, err := p.store.List()
	if err != nil {
		return err
	}
	p.link.SetDevices(len(devs))
	return nil
}

// pairStatus is the JSON of GET /api/pair/status.
type pairStatus struct {
	Account  bool   `json:"account"`
	PagesURL string `json:"pagesUrl"`
	State    string `json:"state"`
	Expires  int64  `json:"expires,omitempty"` // Unix milliseconds
	Name     string `json:"name,omitempty"`
}

func (p *pairer) status() pairStatus {
	s := pairStatus{Account: p.link.acct.ok(), PagesURL: vapidSubject, State: pairIdle}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cur != nil {
		s.State, s.Name = p.cur.state, p.cur.name
		s.Expires = p.cur.expires.UnixMilli()
	}
	return s
}

// routes adds the pairing API. The Host check is in uiHandler. The POST
// also checks the Origin, since it makes a key.
func (p *pairer) routes(mux *http.ServeMux, host string) {
	mux.HandleFunc("GET /api/pair/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, p.status())
	})
	mux.HandleFunc("POST /api/pair", func(w http.ResponseWriter, r *http.Request) {
		if msg := crossSite(r, host); msg != "" {
			http.Error(w, msg, http.StatusForbidden)
			return
		}
		code, expires, err := p.Start()
		switch {
		case errors.Is(err, errNoAccount), errors.Is(err, errNoWS):
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
		case errors.Is(err, errTooMany):
			http.Error(w, err.Error(), http.StatusConflict)
		case err != nil:
			slog.Warn("start pairing", "err", err)
			http.Error(w, err.Error(), http.StatusBadGateway)
		default:
			writeJSON(w, map[string]any{"code": code, "expires": expires.UnixMilli()})
		}
	})
}
