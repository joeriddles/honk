package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
)

// natsAccount is the shared honk account on Synadia Cloud. Its creds only
// allow publish and subscribe on honk.>, and the PWA ships the same creds.
// Device keys keep the messages safe, not the creds.
type natsAccount struct {
	URL   string
	WS    string // the WebSocket URL for phones; empty means derive it from URL
	Creds []byte
}

func (a natsAccount) ok() bool { return a.URL != "" && len(a.Creds) > 0 }

// wsURL gives the NATS WebSocket URL for phones, or "" when honk cannot tell.
// A tls:// URL maps to wss:// on port 443, where Synadia Cloud serves
// WebSockets. A nats:// URL has no known WebSocket port, so it needs WS.
func (a natsAccount) wsURL() string {
	if a.WS != "" {
		return a.WS
	}
	u, err := url.Parse(a.URL)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	switch u.Scheme {
	case "ws", "wss":
		return a.URL
	case "tls":
		return "wss://" + u.Hostname()
	}
	return ""
}

// parseNATSURL reads the content of natscreds/honk.url: the server URL,
// then, after white space, an optional WebSocket URL.
func parseNATSURL(raw string) (serverURL, ws string) {
	f := strings.Fields(raw)
	if len(f) > 0 {
		serverURL = f[0]
	}
	if len(f) > 1 {
		ws = f[1]
	}
	return
}

// linkVersion is the v field of every envelope.
const linkVersion = 1

// inboxPrefix starts every reply subject. The shared creds allow only honk.>,
// so the default _INBOX prefix cannot get replies.
const inboxPrefix = "honk._INBOX."

// maxSkew is the most an envelope's time may differ from the Mac's clock.
// A subscription also drops a box it saw in this window, so no one can
// replay a recorded message.
const maxSkew = 2 * time.Minute

// Envelope is the payload of every NATS message. seal encrypts the whole
// JSON, so the type and the version are private too.
type Envelope struct {
	V    int             `json:"v"`
	TS   int64           `json:"ts"` // Unix milliseconds
	Type string          `json:"type"`
	Body json.RawMessage `json:"body,omitempty"`
}

// pairSubject gives the subject of one pairing, with a random token.
func pairSubject() string { return "honk.pair." + newDeviceID() }

// deviceSubject gives the subject of one paired device.
func deviceSubject(id string) string { return "honk.d." + id }

var errLinkClosed = errors.New("the NATS link is closed")

// natsLink is the Mac's connection to NATS. It is open only while a pairing
// runs or a device is paired. A closed link drops its subscriptions, so the
// caller subscribes again after the link opens.
type natsLink struct {
	acct          natsAccount
	auth          nats.Option   // the creds; a test swaps it for a user and password
	reconnectWait time.Duration // zero means the nats.go default
	inbox         string

	mu         sync.Mutex
	nc         *nats.Conn
	connecting bool
	gen        int // a close makes a connect that is under way discard its conn
	pairing    bool
	devices    int
}

// newNatsLink gives a closed link. A link with no account never opens.
func newNatsLink(acct natsAccount) *natsLink {
	l := &natsLink{acct: acct, inbox: inboxPrefix + newDeviceID()}
	if len(acct.Creds) > 0 {
		l.auth = nats.UserCredentialBytes(acct.Creds)
	}
	return l
}

// startLink makes the link of the running app and opens it if a device is
// paired.
func startLink(store *deviceStore) *natsLink {
	l := newNatsLink(builtinNATS)
	if !l.acct.ok() {
		slog.Info("nats link is off: this build has no NATS account")
		return l
	}
	devs, err := store.List()
	if err != nil {
		slog.Warn("list devices for the nats link", "err", err)
	}
	l.SetDevices(len(devs))
	return l
}

// SetPairing tells the link if a pairing runs. SetPairing and SetDevices
// open or close the link to match, and do not wait for the connection.
func (l *natsLink) SetPairing(on bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pairing = on
	l.apply()
}

// SetDevices tells the link how many devices are paired.
func (l *natsLink) SetDevices(n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.devices = n
	l.apply()
}

func (l *natsLink) apply() {
	want := (l.pairing || l.devices > 0) && l.acct.ok()
	switch {
	case want && l.nc == nil && !l.connecting:
		l.connecting = true
		go l.connect(l.gen)
	case !want:
		l.closeLocked()
	}
}

// Connected reports if the link has a live connection.
func (l *natsLink) Connected() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.nc != nil && l.nc.IsConnected()
}

// Close closes the link whatever SetPairing and SetDevices last said.
func (l *natsLink) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closeLocked()
}

// connect dials outside the lock, so a slow server cannot block the tray.
func (l *natsLink) connect(gen int) {
	opts := []nats.Option{
		nats.Name("honk"),
		l.auth,
		nats.MaxReconnects(-1),
		nats.RetryOnFailedConnect(true),
		nats.CustomInboxPrefix(l.inbox),
		nats.ConnectHandler(func(c *nats.Conn) {
			slog.Info("nats connected", "url", c.ConnectedUrlRedacted())
		}),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) {
			slog.Info("nats disconnected", "err", err)
		}),
		nats.ReconnectHandler(func(c *nats.Conn) {
			slog.Info("nats reconnected", "url", c.ConnectedUrlRedacted())
		}),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) {
			slog.Warn("nats error", "err", err)
		}),
	}
	if l.reconnectWait > 0 {
		opts = append(opts, nats.ReconnectWait(l.reconnectWait))
	}
	nc, err := nats.Connect(l.acct.URL, opts...)
	l.mu.Lock()
	defer l.mu.Unlock()
	if gen != l.gen {
		if nc != nil {
			nc.Close()
		}
		return
	}
	l.connecting = false
	if err != nil {
		slog.Warn("nats open", "err", err)
		return
	}
	l.nc = nc
}

func (l *natsLink) closeLocked() {
	l.gen++
	l.connecting = false
	if l.nc == nil {
		return
	}
	l.nc.Close()
	l.nc = nil
	slog.Info("nats link closed")
}

func (l *natsLink) conn() (*nats.Conn, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.nc == nil {
		return nil, errLinkClosed
	}
	return l.nc, nil
}

// Reply answers one message. It seals the answer with the same key.
type Reply func(typ string, body any) error

// Subscribe calls handle for each message on subject that opens with key.
// A message that does not open, has another version, is too old or was seen
// before is dropped and logged at debug level, without its payload. A reply
// goes only to a subject under inboxPrefix. The returned func unsubscribes.
func (l *natsLink) Subscribe(subject string, key []byte, handle func(Envelope, Reply)) (func(), error) {
	open := func(m *nats.Msg) (Envelope, string, error) {
		if len(m.Data) < nonceSize {
			return Envelope{}, "", errors.New("box too short")
		}
		env, err := openEnvelope(key, m.Data)
		return env, string(m.Data[:nonceSize]), err
	}
	return l.SubscribeRaw(subject, open, func(env Envelope, respond func([]byte) error) {
		handle(env, func(typ string, body any) error {
			box, err := sealEnvelope(key, typ, body)
			if err != nil {
				return err
			}
			return respond(box)
		})
	})
}

// opener opens one message. It gives the envelope and the box nonce, which
// names the box for the replay check.
type opener func(m *nats.Msg) (env Envelope, nonce string, err error)

// SubscribeRaw is Subscribe for a message that does not open with one AES
// key. open does the decryption. SubscribeRaw drops a message that open
// refuses or that has a nonce it saw in the window, and gives handle a func
// that sends a box to the reply subject, if it is under inboxPrefix.
func (l *natsLink) SubscribeRaw(subject string, open opener, handle func(Envelope, func(box []byte) error)) (func(), error) {
	nc, err := l.conn()
	if err != nil {
		return nil, err
	}
	// nats.go calls one subscription's handler from one goroutine, so seen
	// does not need a lock.
	seen := map[string]time.Time{}
	sub, err := nc.Subscribe(subject, func(m *nats.Msg) {
		env, nonce, err := open(m)
		if err == nil {
			err = checkReplay(seen, nonce, time.Now())
		}
		if err != nil {
			slog.Debug("drop nats message", "subject", m.Subject, "err", err)
			return
		}
		handle(env, func(box []byte) error {
			if !strings.HasPrefix(m.Reply, inboxPrefix) {
				return fmt.Errorf("reply subject %q is not an inbox", m.Reply)
			}
			return m.Respond(box)
		})
	})
	if err != nil {
		return nil, err
	}
	return func() { sub.Unsubscribe() }, nil
}

// Publish sends one sealed message.
func (l *natsLink) Publish(subject string, key []byte, typ string, body any) error {
	nc, err := l.conn()
	if err != nil {
		return err
	}
	box, err := sealEnvelope(key, typ, body)
	if err != nil {
		return err
	}
	return nc.Publish(subject, box)
}

// Request sends one sealed message and waits for the sealed answer.
func (l *natsLink) Request(ctx context.Context, subject string, key []byte, typ string, body any) (Envelope, error) {
	nc, err := l.conn()
	if err != nil {
		return Envelope{}, err
	}
	box, err := sealEnvelope(key, typ, body)
	if err != nil {
		return Envelope{}, err
	}
	m, err := nc.RequestWithContext(ctx, subject, box)
	if err != nil {
		return Envelope{}, err
	}
	return openEnvelope(key, m.Data)
}

// checkReplay drops a box it saw in the last maxSkew. The nonce is random per
// box, so it names the box.
func checkReplay(seen map[string]time.Time, nonce string, now time.Time) error {
	for k, t := range seen {
		if now.Sub(t) > 2*maxSkew {
			delete(seen, k)
		}
	}
	if _, ok := seen[nonce]; ok {
		return errors.New("replayed message")
	}
	seen[nonce] = now
	return nil
}

func sealEnvelope(key []byte, typ string, body any) ([]byte, error) {
	env := Envelope{V: linkVersion, TS: time.Now().UnixMilli(), Type: typ}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		env.Body = raw
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return nil, err
	}
	return seal(key, raw)
}

func openEnvelope(key, box []byte) (Envelope, error) {
	raw, err := open(key, box)
	if err != nil {
		return Envelope{}, err
	}
	return decodeEnvelope(raw)
}

// decodeEnvelope reads the JSON of an opened box and checks the version and
// the time.
func decodeEnvelope(raw []byte) (Envelope, error) {
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return Envelope{}, err
	}
	if env.V != linkVersion {
		return Envelope{}, fmt.Errorf("unknown version %d", env.V)
	}
	if d := time.Since(time.UnixMilli(env.TS)); d > maxSkew || d < -maxSkew {
		return Envelope{}, fmt.Errorf("message time is off by %s", d.Round(time.Second))
	}
	return env, nil
}
