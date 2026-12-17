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

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

// The pairing code is "honk1." + base64url(JSON), without padding.
// web/src/mobile/payload.ts reads it, and testdata/pairing-vector.json
// holds a sample that both sides test.
//
// The code holds the NATS user of this Mac: the JWT, the seed and the user
// name. Whoever sees the code can act as that user on the NATS account, so the
// code lasts 2 minutes. It holds no device key. The phone makes the device key
// and sends it in an xkey box, as testdata/xkey-vector.json shows:
//   - The request is a NATS request on the pairing subject.
//   - The payload is the xkey box of the envelope, sealed to the code's x.
//   - The header pairFromHeader holds the phone's xkey public key.
const (
	pairCodePrefix = "honk1."
	pairVersion    = 1
	pairFromHeader = "Honk-Xkey"
)

// pairPayload is the JSON in a pairing code. The field order matters for
// the shared test vector.
type pairPayload struct {
	V int      `json:"v"`
	U string   `json:"u"` // NATS WebSocket URL
	S string   `json:"s"` // pairing subject, honk.u.<n>.pair.<token>
	D string   `json:"d"` // device id
	X string   `json:"x"` // xkey public key of the code
	P string   `json:"p"` // VAPID public key
	N string   `json:"n"` // NATS user name; the phone's subjects start with honk.u.<n>
	J redacted `json:"j"` // NATS user JWT
	E redacted `json:"e"` // NATS user seed
}

// redacted is a string that %v and logs do not show. JSON shows it in full,
// since the pairing code must hold it.
type redacted string

func (redacted) Format(f fmt.State, _ rune) { fmt.Fprint(f, "[redacted]") }
func (redacted) LogValue() slog.Value       { return slog.StringValue("[redacted]") }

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
	deviceKeySize   = 32
	xkeyNonceSize   = 24
)

// Pairing states. The page shows them.
const (
	pairIdle    = "idle"
	pairWaiting = "waiting"
	pairDone    = "done"
	pairExpired = "expired"
)

var (
	errNoAccount = errors.New("honk has no NATS creds, so it cannot pair a phone. Import them in Settings, NATS")
	errNoWS      = errors.New("honk cannot find the WebSocket address of its NATS account")
	errChanged   = errors.New("the NATS creds changed while honk made the code. Try again")
	errTooMany   = fmt.Errorf("%d phones are paired. Unpair one first", maxDevices)
)

// pairing is one run of the pairing window.
type pairing struct {
	gen     int
	state   string
	expires time.Time
	name    string // of the paired phone, when done
	acct    natsAccount
	unsub   func()
	timer   *time.Timer

	keyMu sync.Mutex // the xkey is not safe for an open that runs with a wipe
	kp    nkeys.KeyPair
}

// open opens a pair request box that the phone sealed to the xkey of the
// code. The box nonce names the box for the replay check.
func (c *pairing) open(m *nats.Msg) (Envelope, string, error) {
	from := m.Header.Get(pairFromHeader)
	if from == "" || len(m.Data) > maxPairBody {
		return Envelope{}, "", errors.New("not a pair request")
	}
	c.keyMu.Lock()
	raw, err := c.kp.Open(m.Data, from)
	c.keyMu.Unlock()
	if err != nil {
		return Envelope{}, "", err
	}
	env, err := decodeEnvelope(raw)
	if err != nil {
		return Envelope{}, "", err
	}
	return env, string(m.Data[len(nkeys.XKeyVersionV1) : len(nkeys.XKeyVersionV1)+xkeyNonceSize]), nil
}

// wipe drops the private xkey. The code does not work after it.
func (c *pairing) wipe() {
	c.keyMu.Lock()
	defer c.keyMu.Unlock()
	c.kp.Wipe()
}

// pairer runs the pairing of phones. Only one pairing runs at a time.
type pairer struct {
	link  *natsLink
	store *deviceStore
	// changed runs after the list of devices changes.
	changed func()

	window       time.Duration
	connectWait  time.Duration
	now          func() time.Time
	afterConnect func() // a test runs code here, between the connect and the code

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
	first := p.link.Account()
	if !first.ok() {
		return "", time.Time{}, errNoAccount
	}
	if first.wsURL() == "" {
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
	if p.afterConnect != nil {
		p.afterConnect()
	}
	// The code comes from the account of the open connection, so it never
	// holds creds that the link no longer uses.
	acct, conn, err := p.link.session()
	if err != nil || !acct.sameUser(first) {
		p.link.SetPairing(false)
		return "", time.Time{}, errChanged
	}
	ws := acct.wsURL()
	if ws == "" {
		p.link.SetPairing(false)
		return "", time.Time{}, errNoWS
	}

	kp, err := nkeys.CreateCurveKeys()
	if err != nil {
		p.link.SetPairing(false)
		return "", time.Time{}, err
	}
	pub, err := kp.PublicKey()
	if err != nil {
		kp.Wipe()
		p.link.SetPairing(false)
		return "", time.Time{}, err
	}
	payload := pairPayload{V: pairVersion, U: ws, S: acct.pairSubject(), D: newDeviceID(), X: pub, P: vapid.Public,
		N: acct.Name, J: redacted(acct.JWT), E: redacted(acct.Seed)}
	code, err := payload.code()
	if err != nil {
		kp.Wipe()
		p.link.SetPairing(false)
		return "", time.Time{}, err
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.gen++
	cur := &pairing{gen: p.gen, state: pairWaiting, expires: p.now().Add(p.window), kp: kp, acct: acct}
	unsub, err := p.link.SubscribeRaw(payload.S, cur.open, func(env Envelope, respond func([]byte) error) {
		p.receive(cur, payload.D, env, respond)
	})
	if err != nil {
		kp.Wipe()
		p.link.SetPairing(false)
		return "", time.Time{}, err
	}
	if _, now, err := p.link.session(); err != nil || now != conn {
		unsub()
		kp.Wipe()
		p.link.SetPairing(false)
		return "", time.Time{}, errChanged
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
	p.cur.wipe()
	p.cur = nil
}

// Reset drops the running pairing and lets the link close when no device is
// paired. honk calls it when the NATS account changes, since the code names
// the old account.
func (p *pairer) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cancelLocked()
	p.link.SetPairing(false)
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
	c.wipe()
	c.state = state
	p.link.SetPairing(false)
}

type pairRequest struct {
	Name string           `json:"name"`
	Push PushSubscription `json:"push"`
	Key  string           `json:"key"` // device key, base64url, made by the phone
}

// receive handles one message that opened with the xkey of the code. A bad
// request gets pair.error, and the window stays open. A request with a bad
// key gets no reply, since honk has no key to seal it with.
func (p *pairer) receive(c *pairing, id string, env Envelope, respond func([]byte) error) {
	if env.Type != "pair" {
		return
	}
	var req pairRequest
	if err := json.Unmarshal(env.Body, &req); err != nil {
		slog.Info("pair request refused", "err", err)
		return
	}
	key, err := base64.RawURLEncoding.DecodeString(req.Key)
	if err != nil || len(key) != deviceKeySize {
		slog.Info("pair request refused", "err", "bad device key")
		return
	}
	reply := func(typ string, body any) {
		box, err := sealEnvelope(key, typ, body)
		if err == nil {
			err = respond(box)
		}
		if err != nil {
			slog.Debug("pair reply", "err", err)
		}
	}
	req.Name, err = req.check()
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
	err = p.save(Device{ID: id, Name: req.Name, PairedAt: p.now(), Key: key, Subject: c.acct.deviceSubject(id), Push: req.Push})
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
	if err := r.Push.check(); err != nil {
		return "", err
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

// check refuses a subscription that the push libraries cannot use.
func (s PushSubscription) check() error {
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(s.Endpoint) > 2048 {
		return errors.New("bad push endpoint")
	}
	if !b64Size(s.P256dh, 65) || !b64Size(s.Auth, 16) {
		return errors.New("bad push keys")
	}
	return nil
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
	s := pairStatus{Account: p.link.Account().ok(), PagesURL: vapidSubject, State: pairIdle}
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
