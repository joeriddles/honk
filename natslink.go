package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
)

// natsAccount is one user of a NATS account. Synadia Cloud limits the user to
// publish and subscribe on honk.u.<Name>.>, so every honk subject lives under
// prefix(). The phone gets the JWT and the seed, so it has the same rights.
// Device keys keep the messages safe, not the creds.
type natsAccount struct {
	URL   string
	Name  string // the name claim of the user JWT: one subject token
	JWT   secret // not a secret, but logs do not need all of it
	Seed  secret
	Creds secret // the whole creds file, for nats.go

	ws string // a test sets it to name a WebSocket URL that wsURL cannot derive
}

func (a natsAccount) ok() bool { return a.URL != "" && a.Name != "" && len(a.Creds) > 0 }

// sameUser tells if both accounts name the same user on the same server.
func (a natsAccount) sameUser(b natsAccount) bool {
	return a.Name == b.Name && a.URL == b.URL && bytes.Equal(a.JWT, b.JWT)
}

// wsURL gives the NATS WebSocket URL for phones, or "" when honk cannot tell.
// A tls:// URL maps to wss:// on port 443, where Synadia Cloud serves
// WebSockets. A nats:// URL has no known WebSocket port.
func (a natsAccount) wsURL() string {
	if a.ws != "" {
		return a.ws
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

// prefix starts every subject of the user.
func (a natsAccount) prefix() string { return "honk.u." + a.Name }

// pairSubject gives the subject of one pairing, with a random token.
func (a natsAccount) pairSubject() string { return a.prefix() + ".pair." + newDeviceID() }

// deviceSubject gives the subject of one paired device.
func (a natsAccount) deviceSubject(id string) string { return a.prefix() + ".d." + id }

// ownsDevice tells if the stored subject of a device is one subject under
// the prefix of this user. A device paired under another user name, or
// before the per-user creds, is not.
func (a natsAccount) ownsDevice(d Device) bool {
	rest, ok := strings.CutPrefix(d.Subject, a.prefix()+".d.")
	return ok && rest != "" && !strings.ContainsAny(rest, ".*> ")
}

// inboxPrefix starts every reply subject. The default _INBOX prefix is
// outside the permission of the user, so it cannot get replies.
func (a natsAccount) inboxPrefix() string { return a.prefix() + "._INBOX." }

// isInbox tells if subject is a reply subject that honk may answer.
func (a natsAccount) isInbox(subject string) bool { return strings.HasPrefix(subject, a.inboxPrefix()) }

// maxJWT is the most bytes of user JWT that fit in the QR code of a pairing.
const maxJWT = 2048

// userName is one NATS subject token that honk accepts as a user name.
var userName = regexp.MustCompile(`^[a-z0-9-]{1,63}$`)

// parseCreds reads a creds file. It reads the claims of the user JWT and
// does not check the signature, since the server does that.
func parseCreds(serverURL string, creds []byte) (natsAccount, error) {
	token, err := jwt.ParseDecoratedJWT(creds)
	if err != nil {
		return natsAccount{}, errors.New("the file has no user JWT")
	}
	kp, err := jwt.ParseDecoratedUserNKey(creds)
	if err != nil {
		return natsAccount{}, errors.New("the file has no user seed")
	}
	seed, err := kp.Seed()
	seed = bytes.Clone(seed) // Wipe overwrites the key pair's own copy
	kp.Wipe()
	if err != nil {
		return natsAccount{}, errors.New("the file has no user seed")
	}
	if len(token) > maxJWT {
		return natsAccount{}, fmt.Errorf("the user JWT has %d bytes. honk takes at most %d, so that the pairing code fits in a QR code", len(token), maxJWT)
	}
	name, err := jwtUserName(token)
	if err != nil {
		return natsAccount{}, err
	}
	return natsAccount{URL: serverURL, Name: name, JWT: secret(token), Seed: seed, Creds: bytes.Clone(creds)}, nil
}

// jwtUserName gives the name claim of a user JWT, if it is one subject token.
func jwtUserName(token string) (string, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", errors.New("the user JWT is damaged")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", errors.New("the user JWT is damaged")
	}
	var claims struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return "", errors.New("the user JWT is damaged")
	}
	if claims.Name == "" {
		return "", errors.New("the user JWT has no name")
	}
	if !userName.MatchString(claims.Name) {
		return "", fmt.Errorf("the user name %q must use only lowercase letters, digits and -", claims.Name)
	}
	return claims.Name, nil
}

// linkVersion is the v field of every envelope.
const linkVersion = 1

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

var errLinkClosed = errors.New("the NATS link is closed")

// natsLink is the Mac's connection to NATS. It is open only while a pairing
// runs or a device is paired. A closed link drops its subscriptions, so the
// caller subscribes again after the link opens.
type natsLink struct {
	auth          nats.Option   // nil means the creds of the account; a test swaps it for a user and password
	reconnectWait time.Duration // zero means the nats.go default

	mu         sync.Mutex
	acct       natsAccount
	nc         *nats.Conn
	connecting bool
	gen        int // a close makes a connect that is under way discard its conn
	pairing    bool
	devices    int
}

// newNatsLink gives a closed link. A link with no account never opens.
func newNatsLink(acct natsAccount) *natsLink {
	return &natsLink{acct: acct}
}

// Account gives the account that the link uses.
func (l *natsLink) Account() natsAccount {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.acct
}

// SetAccount swaps the account. It closes the open connection, and opens
// a new one with the new account when a pairing runs or a device is paired.
// The caller subscribes again after the link opens.
func (l *natsLink) SetAccount(acct natsAccount) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.acct = acct
	l.closeLocked()
	l.apply()
}

// startLink makes the link of the running app. It opens when a device is
// paired and the account has creds.
func startLink(store *deviceStore, acct natsAccount) *natsLink {
	l := newNatsLink(acct)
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
		go l.connect(l.gen, l.acct, l.auth)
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
func (l *natsLink) connect(gen int, acct natsAccount, auth nats.Option) {
	if auth == nil {
		auth = nats.UserCredentialBytes(acct.Creds)
	}
	opts := []nats.Option{
		nats.Name("honk"),
		auth,
		nats.MaxReconnects(-1),
		nats.RetryOnFailedConnect(true),
		nats.CustomInboxPrefix(acct.inboxPrefix() + newDeviceID()),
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
	nc, err := nats.Connect(acct.URL, opts...)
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

// session gives the account of the open connection, and a number that names
// the connection. Each close makes a new number, so a caller that kept the
// number can tell if the connection changed. SetAccount closes the
// connection, so the account always belongs to it.
func (l *natsLink) session() (natsAccount, int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.nc == nil {
		return natsAccount{}, 0, errLinkClosed
	}
	return l.acct, l.gen, nil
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
// goes only to a subject under the inbox prefix of the account. The returned func unsubscribes.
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
// that sends a box to the reply subject, if it is under the inbox prefix of the account.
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
			if !l.Account().isInbox(m.Reply) {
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
