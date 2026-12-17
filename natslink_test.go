package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
)

const (
	testUser = "honk"
	testPass = "honk-test"
)

// testAcct is the account of the test links. Its name limits the test server.
var testAcct = natsAccount{Name: "tester", JWT: secret("test.jwt.sig"), Seed: secret("SUTEST"), Creds: []byte("unused")}

func (a natsAccount) at(serverURL string) natsAccount {
	a.URL = serverURL
	return a
}

// startNATS runs a server whose only user may publish and subscribe on
// honk.>, like the creds of a user of the shared account. A zero port picks one.
func startNATS(t *testing.T, port int) *server.Server {
	t.Helper()
	perm := &server.SubjectPermission{Allow: []string{"honk.u.tester.>"}}
	s, err := server.NewServer(&server.Options{
		Host:   "127.0.0.1",
		Port:   port,
		NoLog:  true,
		NoSigs: true,
		Users: []*server.User{{
			Username:    testUser,
			Password:    testPass,
			Permissions: &server.Permissions{Publish: perm, Subscribe: perm},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	go s.Start()
	if !s.ReadyForConnections(5 * time.Second) {
		t.Fatal("nats server is not ready")
	}
	t.Cleanup(s.Shutdown)
	return s
}

func testLink(s *server.Server) *natsLink {
	l := newNatsLink(testAcct.at(s.ClientURL()))
	l.auth = nats.UserInfo(testUser, testPass)
	l.reconnectWait = 50 * time.Millisecond
	return l
}

func openLink(t *testing.T, l *natsLink) {
	t.Helper()
	l.SetPairing(true)
	waitFor(t, "connect", l.Connected)
}

func envJSON(v int, at time.Time) []byte {
	return fmt.Appendf(nil, `{"v":%d,"ts":%d,"type":"x"}`, v, at.UnixMilli())
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestInboxPrefixUnderHonkPermission(t *testing.T) {
	s := startNATS(t, 0)
	connect := func(opts ...nats.Option) *nats.Conn {
		nc, err := nats.Connect(s.ClientURL(), append(opts, nats.UserInfo(testUser, testPass))...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(nc.Close)
		return nc
	}
	responder := connect()
	if _, err := responder.Subscribe("honk.u.tester.echo", func(m *nats.Msg) { m.Respond([]byte("pong")) }); err != nil {
		t.Fatal(err)
	}
	responder.Flush()

	withPrefix := connect(nats.CustomInboxPrefix("honk.u.tester._INBOX.abc"))
	m, err := withPrefix.Request("honk.u.tester.echo", []byte("ping"), 2*time.Second)
	if err != nil || string(m.Data) != "pong" {
		t.Fatalf("request with prefix = %v, %v", m, err)
	}

	plain := connect()
	if _, err := plain.Request("honk.u.tester.echo", []byte("ping"), 300*time.Millisecond); err == nil {
		t.Fatal("request with the default _INBOX prefix worked")
	}
}

func TestLinkOpensAndClosesWithDevices(t *testing.T) {
	s := startNATS(t, 0)
	l := testLink(s)
	t.Cleanup(l.Close)

	l.SetDevices(0)
	if _, err := l.conn(); err != errLinkClosed {
		t.Fatalf("no device, no pairing: conn err = %v", err)
	}
	l.SetDevices(1)
	waitFor(t, "open with a device", l.Connected)
	l.SetPairing(true)
	if !l.Connected() {
		t.Fatal("a pairing closed the link")
	}
	l.SetDevices(0)
	if !l.Connected() {
		t.Fatal("pairing with no device closed the link")
	}
	l.SetPairing(false)
	if l.Connected() {
		t.Fatal("link stayed open with no device and no pairing")
	}
	if err := l.Publish("honk.u.tester.x", newDeviceKey(), "t", nil); err != errLinkClosed {
		t.Fatalf("publish on a closed link = %v", err)
	}
}

func TestLinkWithoutAccountStaysClosed(t *testing.T) {
	l := newNatsLink(natsAccount{})
	l.SetPairing(true)
	l.SetDevices(2)
	if l.Connected() {
		t.Fatal("link opened with no account")
	}
	if _, err := l.conn(); err != errLinkClosed {
		t.Fatalf("conn err = %v", err)
	}
}

func TestSealedRoundTrip(t *testing.T) {
	s := startNATS(t, 0)
	mac, phone := testLink(s), testLink(s)
	t.Cleanup(mac.Close)
	t.Cleanup(phone.Close)
	openLink(t, mac)
	openLink(t, phone)

	key := newDeviceKey()
	subject := testAcct.deviceSubject("dev1")
	type listReq struct{ Since int }
	got := make(chan listReq, 1)
	if _, err := mac.Subscribe(subject, key, func(e Envelope, reply Reply) {
		var r listReq
		if err := json.Unmarshal(e.Body, &r); err != nil || e.Type != "list" {
			t.Errorf("bad request %+v: %v", e, err)
		}
		got <- r
		reply("list.ok", map[string]int{"count": 3})
	}); err != nil {
		t.Fatal(err)
	}
	mac.nc.Flush()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := phone.Request(ctx, subject, key, "list", listReq{Since: 7})
	if err != nil {
		t.Fatal(err)
	}
	if r := <-got; r.Since != 7 {
		t.Fatalf("request body = %+v", r)
	}
	if resp.V != linkVersion || resp.Type != "list.ok" || !strings.Contains(string(resp.Body), `"count":3`) {
		t.Fatalf("response = %+v %s", resp, resp.Body)
	}

	if _, err := phone.Request(ctx, subject, newDeviceKey(), "list", nil); err == nil {
		t.Fatal("a request with another key got an answer")
	}
}

func TestBadMessageIsDropped(t *testing.T) {
	s := startNATS(t, 0)
	mac := testLink(s)
	t.Cleanup(mac.Close)
	openLink(t, mac)

	key := newDeviceKey()
	subject := testAcct.pairSubject()
	var mu sync.Mutex
	var types []string
	if _, err := mac.Subscribe(subject, key, func(e Envelope, _ Reply) {
		mu.Lock()
		types = append(types, e.Type)
		mu.Unlock()
	}); err != nil {
		t.Fatal(err)
	}
	mac.nc.Flush()

	other := testLink(s)
	t.Cleanup(other.Close)
	openLink(t, other)
	now := time.Now()
	oldVersion, _ := seal(key, envJSON(99, now))
	stale, _ := seal(key, envJSON(linkVersion, now.Add(-3*maxSkew)))
	future, _ := seal(key, envJSON(linkVersion, now.Add(3*maxSkew)))
	for _, raw := range [][]byte{[]byte("not a box"), nil, oldVersion, stale, future} {
		if err := other.nc.Publish(subject, raw); err != nil {
			t.Fatal(err)
		}
	}
	wrongKey, _ := sealEnvelope(newDeviceKey(), "forged", nil)
	other.nc.Publish(subject, wrongKey)
	if err := other.Publish(subject, key, "good", nil); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "good message", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(types) > 0
	})
	mu.Lock()
	defer mu.Unlock()
	if len(types) != 1 || types[0] != "good" {
		t.Fatalf("handler saw %v, want only [good]", types)
	}
}

func TestReconnectAfterServerRestart(t *testing.T) {
	s := startNATS(t, 0)
	port := s.Addr().(*net.TCPAddr).Port
	mac := testLink(s)
	t.Cleanup(mac.Close)
	openLink(t, mac)

	key := newDeviceKey()
	got := make(chan string, 1)
	if _, err := mac.Subscribe(testAcct.deviceSubject("r"), key, func(e Envelope, _ Reply) { got <- e.Type }); err != nil {
		t.Fatal(err)
	}

	s.Shutdown()
	s.WaitForShutdown()
	waitFor(t, "disconnect", func() bool { return !mac.Connected() })
	startNATS(t, port)
	waitFor(t, "reconnect", mac.Connected)

	if err := mac.Publish(testAcct.deviceSubject("r"), key, "after", nil); err != nil {
		t.Fatal(err)
	}
	select {
	case typ := <-got:
		if typ != "after" {
			t.Fatalf("type = %q", typ)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no message after the reconnect")
	}
}

func TestSetDoesNotWaitForTheServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { c.Close() })
		}
	}()
	l := newNatsLink(testAcct.at("nats://" + ln.Addr().String()))
	l.auth = nats.UserInfo(testUser, testPass)

	start := time.Now()
	l.SetPairing(true)
	l.Close()
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("SetPairing and Close took %s on a silent server", d)
	}
	time.Sleep(2500 * time.Millisecond) // the dial times out after 2s
	if l.Connected() {
		t.Fatal("a closed link kept a late connection")
	}
}

func TestReplayIsDropped(t *testing.T) {
	s := startNATS(t, 0)
	mac, other := testLink(s), testLink(s)
	t.Cleanup(mac.Close)
	t.Cleanup(other.Close)
	openLink(t, mac)
	openLink(t, other)

	key := newDeviceKey()
	subject := testAcct.deviceSubject("rp")
	got := make(chan string, 4)
	if _, err := mac.Subscribe(subject, key, func(e Envelope, _ Reply) { got <- e.Type }); err != nil {
		t.Fatal(err)
	}
	mac.nc.Flush()

	box, _ := sealEnvelope(key, "once", nil)
	other.nc.Publish(subject, box)
	other.nc.Publish(subject, box)
	other.Publish(subject, key, "next", nil)
	for _, want := range []string{"once", "next"} {
		select {
		case typ := <-got:
			if typ != want {
				t.Fatalf("handler saw %q, want %q", typ, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no %q message", want)
		}
	}
}

func TestReplyGoesOnlyToAnInbox(t *testing.T) {
	s := startNATS(t, 0)
	mac, other := testLink(s), testLink(s)
	t.Cleanup(mac.Close)
	t.Cleanup(other.Close)
	openLink(t, mac)
	openLink(t, other)

	key := newDeviceKey()
	subject := testAcct.deviceSubject("in")
	errs := make(chan error, 1)
	if _, err := mac.Subscribe(subject, key, func(_ Envelope, reply Reply) { errs <- reply("ok", nil) }); err != nil {
		t.Fatal(err)
	}
	mac.nc.Flush()

	box, _ := sealEnvelope(key, "q", nil)
	other.nc.PublishRequest(subject, testAcct.deviceSubject("victim"), box)
	select {
	case err := <-errs:
		if err == nil {
			t.Fatal("the Mac replied to a subject outside the inbox")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not run")
	}
}

// web/src/mobile/envelope.test.ts checks the same vector.
func TestEnvelopeVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/envelope-vector.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Key, Nonce, Type, Plaintext, Box string
		TS                               int64
		Body                             json.RawMessage
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	key, _ := hex.DecodeString(v.Key)
	nonce, _ := hex.DecodeString(v.Nonce)
	plain, err := json.Marshal(Envelope{V: linkVersion, TS: v.TS, Type: v.Type, Body: v.Body})
	if err != nil {
		t.Fatal(err)
	}
	if string(plain) != v.Plaintext {
		t.Fatalf("envelope JSON = %s, want %s", plain, v.Plaintext)
	}
	box, err := sealNonce(key, nonce, plain)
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
