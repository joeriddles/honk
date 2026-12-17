package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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
	mac.acct.WS = testWS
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
	return pairEnv{p: p, phone: phone, h: uiHandler(testHost, nil, nil, testStore(t), p), store: store, changes: n}
}

func (e pairEnv) newCode(t *testing.T) (pairPayload, []byte) {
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

func decodeCode(t *testing.T, code string) (pairPayload, []byte) {
	t.Helper()
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(code, pairCodePrefix))
	if err != nil || !strings.HasPrefix(code, pairCodePrefix) {
		t.Fatalf("bad code %q: %v", code, err)
	}
	var p pairPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	key, err := base64.RawURLEncoding.DecodeString(p.K)
	if err != nil {
		t.Fatal(err)
	}
	return p, key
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

func (e pairEnv) request(p pairPayload, key []byte, typ string, body any) (Envelope, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return e.phone.Request(ctx, p.S, key, typ, body)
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
	p, key := e.newCode(t)
	vapid, _ := e.store.VAPID()
	if p.V != 1 || p.U != testWS || p.P != vapid.Public || len(key) != 32 || !strings.HasPrefix(p.S, "honk.pair.") || p.D == "" {
		t.Fatalf("payload = %+v", p)
	}
	if s := e.status(t); s.State != pairWaiting || s.Expires == 0 {
		t.Fatalf("status = %+v", s)
	}
	e.p.link.nc.Flush()

	resp, err := e.request(p, key, "pair", pairRequest{Name: "  Test\x07 Phone ", Push: okPush})
	if err != nil || resp.Type != "pair.ok" {
		t.Fatalf("reply = %+v, %v", resp, err)
	}
	devs, err := e.store.List()
	if err != nil || len(devs) != 1 {
		t.Fatalf("devices = %+v, %v", devs, err)
	}
	d := devs[0]
	if d.ID != p.D || d.Name != "Test Phone" || d.Subject != deviceSubject(p.D) || d.Push != okPush ||
		d.PairedAt.IsZero() || base64.RawURLEncoding.EncodeToString(d.Key) != p.K {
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
	if _, err := e.request(p, key, "pair", pairRequest{Name: "Again", Push: okPush}); err == nil {
		t.Fatal("the subject still answered after a pairing")
	}
}

func TestPairBadMessagesAreIgnored(t *testing.T) {
	e := newPairEnv(t)
	p, key := e.newCode(t)
	e.p.link.nc.Flush()

	if _, err := e.request(p, newDeviceKey(), "pair", pairRequest{Name: "x", Push: okPush}); err == nil {
		t.Error("a request with another key got a reply")
	}
	if _, err := e.request(p, key, "other", nil); err == nil {
		t.Error("another type got a reply")
	}
	bad := okPush
	bad.Endpoint = "http://push.example.invalid/x"
	for name, body := range map[string]any{
		"http endpoint": pairRequest{Name: "x", Push: bad},
		"short keys":    pairRequest{Name: "x", Push: PushSubscription{Endpoint: okPush.Endpoint, P256dh: "AA", Auth: "AA"}},
		"no body":       nil,
		"wrong shape":   []int{1},
	} {
		resp, err := e.request(p, key, "pair", body)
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
	if resp, err := e.request(p, key, "pair", pairRequest{Name: "ok", Push: okPush}); err != nil || resp.Type != "pair.ok" {
		t.Fatalf("a good request after bad ones: %+v, %v", resp, err)
	}
}

func TestPairExpires(t *testing.T) {
	e := newPairEnv(t)
	e.p.window = 150 * time.Millisecond
	p, key := e.newCode(t)
	waitFor(t, "expiry", func() bool { return e.status(t).State == pairExpired })
	if e.p.link.Connected() {
		t.Fatal("the link stayed open after the window ended with no device")
	}
	if _, err := e.request(p, key, "pair", pairRequest{Name: "late", Push: okPush}); err == nil {
		t.Fatal("an expired code got a reply")
	}
	if devs, _ := e.store.List(); len(devs) != 0 {
		t.Fatalf("saved %+v", devs)
	}
}

func TestPairSecondCodeCancelsFirst(t *testing.T) {
	e := newPairEnv(t)
	p1, key1 := e.newCode(t)
	p2, key2 := e.newCode(t)
	if p1.S == p2.S || p1.D == p2.D || p1.K == p2.K {
		t.Fatal("two codes share a field")
	}
	e.p.link.nc.Flush()
	if _, err := e.request(p1, key1, "pair", pairRequest{Name: "old", Push: okPush}); err == nil {
		t.Fatal("the first code still works")
	}
	if resp, err := e.request(p2, key2, "pair", pairRequest{Name: "new", Push: okPush}); err != nil || resp.Type != "pair.ok" {
		t.Fatalf("second code: %+v, %v", resp, err)
	}
	if devs, _ := e.store.List(); len(devs) != 1 || devs[0].ID != p2.D {
		t.Fatalf("devices = %+v", devs)
	}
}

func TestPairWithoutAccount(t *testing.T) {
	store := newDeviceStore(filepath.Join(t.TempDir(), "devices.json"))
	p := newPairer(newNatsLink(natsAccount{}), store, func() {})
	h := uiHandler(testHost, nil, nil, testStore(t), p)
	w := do(t, h, "POST", "/api/pair", "", map[string]string{"Origin": "http://" + testHost})
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "no NATS account") {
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
		e.store.Add(Device{ID: id, Name: id, Key: newDeviceKey(), Subject: deviceSubject(id)})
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
	p, key := e.newCode(t)
	pub, err := base64.RawURLEncoding.DecodeString(p.P)
	if err != nil || len(pub) != 65 || pub[0] != 4 {
		t.Errorf("p = %q", p.P)
	}
	if len(key) != 32 {
		t.Errorf("k has %d bytes", len(key))
	}
	if n := len(p.D); n < 1 || n > 64 || strings.Trim(p.D, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
		t.Errorf("d = %q", p.D)
	}
	if strings.Trim(p.S, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_.-") != "" || !strings.HasPrefix(p.S, "honk.pair.") {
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
		{natsAccount{URL: "tls://x:4222", WS: "wss://other.invalid:8443"}, "wss://other.invalid:8443"},
		{natsAccount{URL: "wss://host.invalid"}, "wss://host.invalid"},
		{natsAccount{URL: "nats://127.0.0.1:4222"}, ""},
		{natsAccount{}, ""},
	} {
		if got := c.acct.wsURL(); got != c.want {
			t.Errorf("wsURL(%+v) = %q, want %q", c.acct, got, c.want)
		}
	}
	if u, ws := parseNATSURL("tls://a:4222 wss://b\n"); u != "tls://a:4222" || ws != "wss://b" {
		t.Errorf("parseNATSURL = %q, %q", u, ws)
	}
	if u, ws := parseNATSURL(" tls://a\n"); u != "tls://a" || ws != "" {
		t.Errorf("parseNATSURL = %q, %q", u, ws)
	}
}
