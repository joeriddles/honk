package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
)

const testWS = "ws://localhost:8080"

var okPush = PushSubscription{
	Endpoint: "https://push.example.invalid/send/abc",
	P256dh:   base64.RawURLEncoding.EncodeToString(append([]byte{4}, make([]byte, 64)...)),
	Auth:     base64.RawURLEncoding.EncodeToString(make([]byte, 16)),
}

type pairEnv struct {
	p     *pairer
	phone *natsLink
	h     http.Handler
	store *deviceStore
	// changes counts calls of the changed hook.
	changes *atomic.Int32
}

func newPairEnv(t *testing.T) pairEnv {
	t.Helper()
	s := startNATS(t, 0)
	mac, phone := testLink(s), testLink(s)
	mac.acct.ws = testWS
	t.Cleanup(mac.Close)
	t.Cleanup(phone.Close)
	openLink(t, phone)
	store := newDeviceStore(filepath.Join(t.TempDir(), "devices.json"))
	n := new(atomic.Int32)
	p := newPairer(mac, store, func() { n.Add(1) })
	t.Cleanup(func() {
		p.mu.Lock()
		p.cancelLocked()
		p.mu.Unlock()
	})
	return pairEnv{p: p, phone: phone, h: uiHandler(testHost, nil, nil, testStore(t), p, nil, nil), store: store, changes: n}
}

func (e pairEnv) newCode(t *testing.T) pairPayload {
	t.Helper()
	w := do(t, e.h, "POST", "/api/pair", "", map[string]string{"Origin": "http://" + testHost})
	if w.Code != http.StatusOK {
		t.Fatalf("POST /api/pair: %d %s", w.Code, w.Body)
	}
	var out struct {
		Code    string `json:"code"`
		Expires int64  `json:"expires"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || out.Expires <= time.Now().UnixMilli() {
		t.Fatalf("response %s, err %v", w.Body, err)
	}
	return decodeCode(t, out.Code)
}

func decodeCode(t *testing.T, code string) pairPayload {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, pairCodePrefix))
	if err != nil || !strings.HasPrefix(code, pairCodePrefix) {
		t.Fatalf("bad code %q: %v", code, err)
	}
	var p pairPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// phone is a test phone: its xkey pair and its device key.
type phone struct {
	kp  nkeys.KeyPair
	pub string
	key []byte
}

func newPhone(t *testing.T) phone {
	t.Helper()
	kp, err := nkeys.CreateCurveKeys()
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := kp.PublicKey()
	return phone{kp: kp, pub: pub, key: newDeviceKey()}
}

// box seals an envelope to the xkey recipient.
func (ph phone) box(t *testing.T, recipient string, typ string, body any) []byte {
	t.Helper()
	env := Envelope{V: linkVersion, TS: time.Now().UnixMilli(), Type: typ}
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		env.Body = raw
	}
	raw, _ := json.Marshal(env)
	box, err := ph.kp.Seal(raw, recipient)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

func (ph phone) pairBody(name string, push PushSubscription) map[string]any {
	return map[string]any{"name": name, "push": push, "key": base64.RawURLEncoding.EncodeToString(ph.key)}
}

func (e pairEnv) linkDevices() int {
	e.p.link.mu.Lock()
	defer e.p.link.mu.Unlock()
	return e.p.link.devices
}

func (e pairEnv) status(t *testing.T) pairStatus {
	t.Helper()
	w := do(t, e.h, "GET", "/api/pair/status", "", nil)
	var s pairStatus
	if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

// send makes a pair request with the box and the sender header. A reply
// opens with the device key of the phone.
func (e pairEnv) send(p pairPayload, ph phone, from string, box []byte) (Envelope, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	nc, err := e.phone.conn()
	if err != nil {
		return Envelope{}, err
	}
	m := &nats.Msg{Subject: p.S, Data: box, Header: nats.Header{}}
	if from != "" {
		m.Header.Set(pairFromHeader, from)
	}
	r, err := nc.RequestMsgWithContext(ctx, m)
	if err != nil {
		return Envelope{}, err
	}
	return openEnvelope(ph.key, r.Data)
}

// request seals typ and body to the xkey of the code, as the phone does.
func (e pairEnv) request(t *testing.T, p pairPayload, ph phone, typ string, body any) (Envelope, error) {
	t.Helper()
	return e.send(p, ph, ph.pub, ph.box(t, p.X, typ, body))
}

func TestPairRoutesCheckHostAndOrigin(t *testing.T) {
	e := newPairEnv(t)
	for name, hdr := range map[string]map[string]string{
		"no Origin":  nil,
		"bad Origin": {"Origin": "https://evil.example"},
	} {
		if w := do(t, e.h, "POST", "/api/pair", "", hdr); w.Code != http.StatusForbidden {
			t.Errorf("%s: status %d, want 403", name, w.Code)
		}
	}
	if e.p.link.Connected() || e.p.cur != nil {
		t.Error("a refused request started a pairing")
	}
	for _, c := range []struct{ method, path string }{{"POST", "/api/pair"}, {"GET", "/api/pair/status"}, {"GET", "/pair"}} {
		r := httptest.NewRequest(c.method, c.path, nil)
		r.Host = "evil.example:1234"
		r.Header.Set("Origin", "http://"+r.Host)
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s %s with a bad Host: status %d, want 403", c.method, c.path, w.Code)
		}
	}
}

func TestPairServesPage(t *testing.T) {
	e := newPairEnv(t)
	want, err := webDist.ReadFile("web/dist/pair.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/pair", "/pair/"} {
		w := do(t, e.h, "GET", path, "", nil)
		if w.Code != http.StatusOK || w.Body.String() != string(want) {
			t.Errorf("GET %s: status %d, body is not pair.html", path, w.Code)
		}
	}
}

func TestPairNewCodeAndSealedPair(t *testing.T) {
	e := newPairEnv(t)
	if s := e.status(t); s.State != pairIdle || !s.Account || s.PagesURL == "" {
		t.Fatalf("first status = %+v", s)
	}
	p := e.newCode(t)
	vapid, _ := e.store.VAPID()
	if p.V != 1 || p.N != testAcct.Name || string(p.J) != string(testAcct.JWT) || string(p.E) != string(testAcct.Seed) || p.U != testWS || p.P != vapid.Public || !nkeys.IsValidPublicCurveKey(p.X) || !strings.HasPrefix(p.S, testAcct.prefix()+".pair.") || p.D == "" {
		t.Fatalf("payload = %+v", p)
	}
	if s := e.status(t); s.State != pairWaiting || s.Expires == 0 {
		t.Fatalf("status = %+v", s)
	}
	e.p.link.nc.Flush()

	ph := newPhone(t)
	resp, err := e.request(t, p, ph, "pair", ph.pairBody("  Test\x07 Phone ", okPush))
	if err != nil || resp.Type != "pair.ok" {
		t.Fatalf("reply = %+v, %v", resp, err)
	}
	devs, err := e.store.List()
	if err != nil || len(devs) != 1 {
		t.Fatalf("devices = %+v, %v", devs, err)
	}
	d := devs[0]
	if d.ID != p.D || d.Name != "Test Phone" || d.Subject != testAcct.deviceSubject(p.D) || d.Push != okPush ||
		d.PairedAt.IsZero() || !bytes.Equal(d.Key, ph.key) {
		t.Fatalf("device = %+v", d)
	}
	if s := e.status(t); s.State != pairDone || s.Name != "Test Phone" {
		t.Fatalf("status after pair = %+v", s)
	}
	if e.linkDevices() != 1 || e.changes.Load() != 1 {
		t.Fatalf("devices on link = %d, changes = %d", e.linkDevices(), e.changes.Load())
	}
	if !e.p.link.Connected() {
		t.Fatal("the link closed with a paired device")
	}
	// The window closed: a second request gets no answer.
	if _, err := e.request(t, p, ph, "pair", ph.pairBody("Again", okPush)); err == nil {
		t.Fatal("the subject still answered after a pairing")
	}
}

func TestPairBadMessagesAreIgnored(t *testing.T) {
	e := newPairEnv(t)
	p := e.newCode(t)
	e.p.link.nc.Flush()
	ph, other := newPhone(t), newPhone(t)
	good := ph.pairBody("x", okPush)

	if _, err := e.request(t, p, ph, "other", nil); err == nil {
		t.Error("another type got a reply")
	}
	// Sealed to another recipient, such as the xkey of a cancelled code.
	if _, err := e.send(p, ph, ph.pub, ph.box(t, other.pub, "pair", good)); err == nil {
		t.Error("a box for another xkey got a reply")
	}
	// The header names a key that did not seal the box.
	if _, err := e.send(p, ph, other.pub, ph.box(t, p.X, "pair", good)); err == nil {
		t.Error("a wrong sender key got a reply")
	}
	for name, from := range map[string]string{"no sender": "", "bad sender": "XNOTAKEY"} {
		if _, err := e.send(p, ph, from, ph.box(t, p.X, "pair", good)); err == nil {
			t.Errorf("%s got a reply", name)
		}
	}
	old, _ := sealEnvelope(ph.key, "pair", good)
	if _, err := e.send(p, ph, "", old); err == nil {
		t.Error("an AES box got a reply")
	}
	if _, err := e.send(p, ph, ph.pub, make([]byte, maxPairBody+1)); err == nil {
		t.Error("a large box got a reply")
	}
	stale := Envelope{V: linkVersion, TS: time.Now().Add(-3 * time.Minute).UnixMilli(), Type: "pair"}
	raw, _ := json.Marshal(stale)
	box, _ := ph.kp.Seal(raw, p.X)
	if _, err := e.send(p, ph, ph.pub, box); err == nil {
		t.Error("an old message got a reply")
	}
	short := ph.pairBody("x", okPush)
	for name, key := range map[string]string{
		"short key":   base64.RawURLEncoding.EncodeToString(make([]byte, 16)),
		"long key":    base64.RawURLEncoding.EncodeToString(make([]byte, 33)),
		"no key":      "",
		"bad base 64": "!!!",
	} {
		short["key"] = key
		if _, err := e.request(t, p, ph, "pair", short); err == nil {
			t.Errorf("%s got a reply", name)
		}
	}
	for name, body := range map[string]any{"no body": nil, "wrong shape": []int{1}} {
		if _, err := e.request(t, p, ph, "pair", body); err == nil {
			t.Errorf("%s got a reply", name)
		}
	}

	bad := okPush
	bad.Endpoint = "http://push.example.invalid/x"
	for name, push := range map[string]PushSubscription{
		"http endpoint": bad,
		"short keys":    {Endpoint: okPush.Endpoint, P256dh: "AA", Auth: "AA"},
	} {
		resp, err := e.request(t, p, ph, "pair", ph.pairBody("x", push))
		if err != nil || resp.Type != "pair.error" {
			t.Errorf("%s: reply %+v, %v", name, resp, err)
		}
	}
	if devs, _ := e.store.List(); len(devs) != 0 {
		t.Fatalf("a bad request saved %+v", devs)
	}
	if e.status(t).State != pairWaiting {
		t.Fatal("a bad request ended the window")
	}
	if resp, err := e.request(t, p, ph, "pair", ph.pairBody("ok", okPush)); err != nil || resp.Type != "pair.ok" {
		t.Fatalf("a good request after bad ones: %+v, %v", resp, err)
	}
}

func TestPairDropsAReplay(t *testing.T) {
	e := newPairEnv(t)
	p := e.newCode(t)
	e.p.link.nc.Flush()
	ph := newPhone(t)
	bad := okPush
	bad.Endpoint = "http://push.example.invalid/x"
	box := ph.box(t, p.X, "pair", ph.pairBody("x", bad))
	if resp, err := e.send(p, ph, ph.pub, box); err != nil || resp.Type != "pair.error" {
		t.Fatalf("first send: %+v, %v", resp, err)
	}
	if _, err := e.send(p, ph, ph.pub, box); err == nil {
		t.Fatal("a replayed box got a reply")
	}
}

func TestPairExpires(t *testing.T) {
	e := newPairEnv(t)
	e.p.window = 150 * time.Millisecond
	p := e.newCode(t)
	waitFor(t, "expiry", func() bool { return e.status(t).State == pairExpired })
	if e.p.link.Connected() {
		t.Fatal("the link stayed open after the window ended with no device")
	}
	ph := newPhone(t)
	if _, err := e.request(t, p, ph, "pair", ph.pairBody("late", okPush)); err == nil {
		t.Fatal("an expired code got a reply")
	}
	if devs, _ := e.store.List(); len(devs) != 0 {
		t.Fatalf("saved %+v", devs)
	}
}

func TestPairSecondCodeCancelsFirst(t *testing.T) {
	e := newPairEnv(t)
	p1 := e.newCode(t)
	p2 := e.newCode(t)
	if p1.S == p2.S || p1.D == p2.D || p1.X == p2.X {
		t.Fatal("two codes share a field")
	}
	e.p.link.nc.Flush()
	ph := newPhone(t)
	if _, err := e.request(t, p1, ph, "pair", ph.pairBody("old", okPush)); err == nil {
		t.Fatal("the first code still works")
	}
	// The phone has the new subject but a box for the cancelled xkey.
	if _, err := e.send(p2, ph, ph.pub, ph.box(t, p1.X, "pair", ph.pairBody("stale", okPush))); err == nil {
		t.Fatal("a box for the cancelled xkey got a reply")
	}
	if resp, err := e.request(t, p2, ph, "pair", ph.pairBody("new", okPush)); err != nil || resp.Type != "pair.ok" {
		t.Fatalf("second code: %+v, %v", resp, err)
	}
	if devs, _ := e.store.List(); len(devs) != 1 || devs[0].ID != p2.D {
		t.Fatalf("devices = %+v", devs)
	}
}

func TestPairWipesTheXkeyWhenTheCodeEnds(t *testing.T) {
	e := newPairEnv(t)
	e.newCode(t)
	cur := e.p.cur
	before, _ := cur.kp.Seed()
	e.newCode(t)
	after, _ := cur.kp.Seed()
	if string(before) == string(after) {
		t.Fatal("a new code did not wipe the old xkey")
	}
}

func TestPairWithoutAccount(t *testing.T) {
	store := newDeviceStore(filepath.Join(t.TempDir(), "devices.json"))
	p := newPairer(newNatsLink(natsAccount{}), store, func() {})
	h := uiHandler(testHost, nil, nil, testStore(t), p, nil, nil)
	w := do(t, h, "POST", "/api/pair", "", map[string]string{"Origin": "http://" + testHost})
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "no NATS creds") {
		t.Fatalf("POST: %d %s", w.Code, w.Body)
	}
	var s pairStatus
	json.Unmarshal(do(t, h, "GET", "/api/pair/status", "", nil).Body.Bytes(), &s)
	if s.Account {
		t.Fatalf("status = %+v", s)
	}
}

func TestPairRefusesAnEleventhPhone(t *testing.T) {
	e := newPairEnv(t)
	for i := 0; i < maxDevices; i++ {
		e.store.Add(Device{ID: string(rune('a' + i)), Key: newDeviceKey()})
	}
	w := do(t, e.h, "POST", "/api/pair", "", map[string]string{"Origin": "http://" + testHost})
	if w.Code != http.StatusConflict {
		t.Fatalf("status %d, want 409", w.Code)
	}
}

func TestUnpairRemovesDeviceAndTellsLink(t *testing.T) {
	e := newPairEnv(t)
	for _, id := range []string{"a", "b"} {
		e.store.Add(Device{ID: id, Name: id, Key: newDeviceKey(), Subject: testAcct.deviceSubject(id)})
	}
	e.p.link.SetDevices(2)
	waitFor(t, "connect", e.p.link.Connected)
	if err := e.p.Unpair("a"); err != nil {
		t.Fatal(err)
	}
	if devs, _ := e.store.List(); len(devs) != 1 || devs[0].ID != "b" {
		t.Fatalf("devices = %+v", devs)
	}
	if e.linkDevices() != 1 || e.changes.Load() != 1 {
		t.Fatalf("devices on link = %d, changes = %d", e.linkDevices(), e.changes.Load())
	}
	if err := e.p.Unpair("b"); err != nil {
		t.Fatal(err)
	}
	if e.linkDevices() != 0 || e.p.link.Connected() {
		t.Fatal("the link stayed open with no device")
	}
}

func TestPairCodeMatchesSharedVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/pairing-vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Payload pairPayload `json:"payload"`
		Code    string      `json:"code"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	got, err := v.Payload.code()
	if err != nil || got != v.Code {
		t.Fatalf("code = %q, %v\nwant %q", got, err, v.Code)
	}
}

func TestPairCodeFieldsFitPayloadTS(t *testing.T) {
	e := newPairEnv(t)
	p := e.newCode(t)
	pub, err := base64.RawURLEncoding.DecodeString(p.P)
	if err != nil || len(pub) != 65 || pub[0] != 4 {
		t.Errorf("p = %q", p.P)
	}
	if !nkeys.IsValidPublicCurveKey(p.X) {
		t.Errorf("x = %q", p.X)
	}
	if n := len(p.D); n < 1 || n > 64 || strings.Trim(p.D, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
		t.Errorf("d = %q", p.D)
	}
	if strings.Trim(p.S, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.-") != "" || !strings.HasPrefix(p.S, testAcct.prefix()+".pair.") {
		t.Errorf("s = %q", p.S)
	}
}

func TestWSURL(t *testing.T) {
	for _, c := range []struct {
		acct natsAccount
		want string
	}{
		{natsAccount{URL: "tls://connect.example.invalid:4222"}, "wss://connect.example.invalid"},
		{natsAccount{URL: "tls://connect.example.invalid"}, "wss://connect.example.invalid"},
		{natsAccount{URL: "wss://host.invalid"}, "wss://host.invalid"},
		{natsAccount{URL: "nats://127.0.0.1:4222"}, ""},
		{natsAccount{}, ""},
	} {
		if got := c.acct.wsURL(); got != c.want {
			t.Errorf("wsURL(%+v) = %q, want %q", c.acct, got, c.want)
		}
	}
}

type xkeyVector struct {
	MacSeed     string `json:"macSeed"`
	MacPublic   string `json:"macPublic"`
	PhoneSeed   string `json:"phoneSeed"`
	PhonePublic string `json:"phonePublic"`
	Nonce       string `json:"nonce"`
	Plaintext   string `json:"plaintext"`
	Box         string `json:"box"`
}

// web/src/mobile/xkey.test.ts checks the same vector.
func TestXkeyBoxMatchesSharedVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/xkey-vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var v xkeyVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	mac, err := nkeys.FromCurveSeed([]byte(v.MacSeed))
	if err != nil {
		t.Fatal(err)
	}
	phoneKP, err := nkeys.FromCurveSeed([]byte(v.PhoneSeed))
	if err != nil {
		t.Fatal(err)
	}
	if pub, _ := mac.PublicKey(); pub != v.MacPublic {
		t.Errorf("mac public = %s", pub)
	}
	if pub, _ := phoneKP.PublicKey(); pub != v.PhonePublic {
		t.Errorf("phone public = %s", pub)
	}
	nonce, _ := hex.DecodeString(v.Nonce)
	box, err := phoneKP.SealWithRand([]byte(v.Plaintext), v.MacPublic, bytes.NewReader(nonce))
	if err != nil || hex.EncodeToString(box) != v.Box {
		t.Fatalf("box = %x, %v", box, err)
	}
	plain, err := mac.Open(box, v.PhonePublic)
	if err != nil || string(plain) != v.Plaintext {
		t.Fatalf("open = %q, %v", plain, err)
	}
}

func TestPairRefusesCredsThatChangeDuringStart(t *testing.T) {
	e := newPairEnv(t)
	e.p.afterConnect = func() {
		a := e.p.link.Account()
		a.JWT = secret("another.jwt.sig")
		e.p.link.SetAccount(a)
		waitFor(t, "reconnect", e.p.link.Connected)
	}
	code, _, err := e.p.Start()
	if !errors.Is(err, errChanged) || code != "" {
		t.Fatalf("Start = %q, %v; want errChanged", code, err)
	}
	if e.p.cur != nil {
		t.Fatal("a pairing runs with stale creds")
	}
}
