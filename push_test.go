package main

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

func testSub(t *testing.T, endpoint string) PushSubscription {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return PushSubscription{
		Endpoint: endpoint,
		P256dh:   base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(randomBytes(16)),
	}
}

func pushActions(n int) []Action {
	var as []Action
	for i := 1; i <= n; i++ {
		as = append(as, Action{Kind: KindReview, Repo: "acme/widgets", Number: i, Title: "Fix the thing", URL: "https://github.com/acme/widgets/pull/" + string(rune('0'+i%10))})
	}
	return as
}

func TestBuildPushSinglePR(t *testing.T) {
	as := pushActions(1)
	raw, err := buildPush(as, 4, false, time.Unix(1700000000, 0))
	if err != nil {
		t.Fatal(err)
	}
	var p pushPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	n := BuildNotification(as, false)
	if p.V != pushVersion || p.Title != n.Title || p.Body != n.Body || p.URL != as[0].URL || p.Count != 4 || p.At != 1700000000 {
		t.Errorf("payload = %+v", p)
	}
	if len(p.PRs) != 1 || p.PRs[0].Repo != "acme/widgets" || p.PRs[0].Kind != KindReview {
		t.Errorf("prs = %+v", p.PRs)
	}
}

func TestBuildPushBatchHasNoURL(t *testing.T) {
	raw, _ := buildPush(pushActions(3), 3, true, time.Now())
	var p pushPayload
	json.Unmarshal(raw, &p)
	if p.URL != "" || len(p.PRs) != 3 {
		t.Errorf("payload = %+v", p)
	}
	if strings.Contains(string(raw), `"url":""`) {
		t.Error("an empty url must be left out")
	}
}

func TestBuildPushBudgetKeepsCount(t *testing.T) {
	as := pushActions(200)
	for i := range as {
		as[i].Title = strings.Repeat("x", 200)
	}
	raw, err := buildPush(as, 200, false, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > pushBudget {
		t.Errorf("payload is %d bytes, budget %d", len(raw), pushBudget)
	}
	var p pushPayload
	json.Unmarshal(raw, &p)
	if p.Count != 200 || len(p.PRs) == 0 || len(p.PRs) >= 200 {
		t.Errorf("count %d, rows %d", p.Count, len(p.PRs))
	}
	if p.PRs[0].Number != 1 {
		t.Error("the budget must drop rows from the end")
	}
}

type pushEnv struct {
	store *deviceStore
	p     *pusher
	mu    sync.Mutex
	calls map[string]int // device ID -> sends
	opts  []*webpush.Options
	reply func(d Device) *http.Response
	moved int
}

func newPushEnv(t *testing.T, ids ...string) *pushEnv {
	t.Helper()
	e := &pushEnv{store: newDeviceStore(filepath.Join(t.TempDir(), "devices.json")), calls: map[string]int{}}
	for _, id := range ids {
		d := Device{ID: id, Name: id, Key: newDeviceKey(), Push: testSub(t, "https://push.example.invalid/secret-"+id)}
		if err := e.store.Add(d); err != nil {
			t.Fatal(err)
		}
	}
	e.reply = func(Device) *http.Response { return respond(201, nil) }
	e.p = newPusher(e.store, func() { e.mu.Lock(); e.moved++; e.mu.Unlock() })
	e.p.send = func(_ context.Context, _ []byte, sub PushSubscription, o *webpush.Options) (*http.Response, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		id := strings.TrimPrefix(sub.Endpoint, "https://push.example.invalid/secret-")
		e.calls[id]++
		e.opts = append(e.opts, o)
		return e.reply(Device{ID: id}), nil
	}
	return e
}

func respond(code int, h map[string]string) *http.Response {
	r := httptest.NewRecorder()
	for k, v := range h {
		r.Header().Set(k, v)
	}
	r.WriteHeader(code)
	return r.Result()
}

func TestPushSendsToEveryDevice(t *testing.T) {
	e := newPushEnv(t, "a", "b")
	e.p.Push(pushActions(1), 1, false, true)
	e.p.Wait()
	if e.calls["a"] != 1 || e.calls["b"] != 1 {
		t.Errorf("calls = %v", e.calls)
	}
	o := e.opts[0]
	if o.TTL != pushTTL || o.Urgency != webpush.UrgencyHigh || o.Subscriber != vapidSubject {
		t.Errorf("options = %+v", o)
	}
	if strings.Contains(o.Subscriber, "@") {
		t.Error("the VAPID subject must hold no email")
	}
}

func TestPushUrgency(t *testing.T) {
	e := newPushEnv(t, "a")
	e.p.Push(pushActions(1), 1, false, false)
	e.p.Wait()
	if e.opts[0].Urgency != webpush.UrgencyNormal {
		t.Errorf("urgency = %q", e.opts[0].Urgency)
	}
}

func TestPushWithNoDevicesOrActions(t *testing.T) {
	e := newPushEnv(t)
	e.p.Push(pushActions(1), 1, false, true)
	e.p.Push(nil, 0, false, true)
	e.p.Wait()
	if len(e.calls) != 0 {
		t.Errorf("calls = %v", e.calls)
	}
	var nilPusher *pusher
	nilPusher.Push(pushActions(1), 1, false, true)
}

func TestPushGoneFlagsDevice(t *testing.T) {
	for _, code := range []int{404, 410} {
		e := newPushEnv(t, "a", "b")
		e.reply = func(d Device) *http.Response {
			if d.ID == "a" {
				return respond(code, nil)
			}
			return respond(201, nil)
		}
		e.p.Push(pushActions(1), 1, false, true)
		e.p.Wait()
		devs, _ := e.store.List()
		if len(devs) != 2 {
			t.Fatalf("%d: the device must stay, got %d", code, len(devs))
		}
		for _, d := range devs {
			if d.NeedsRepair != (d.ID == "a") {
				t.Errorf("%d: device %s NeedsRepair = %v", code, d.ID, d.NeedsRepair)
			}
		}
		if e.moved != 1 {
			t.Errorf("%d: the menu changed %d times", code, e.moved)
		}
		e.p.Push(pushActions(1), 1, false, true)
		e.p.Wait()
		if e.calls["a"] != 1 || e.calls["b"] != 2 {
			t.Errorf("%d: a flagged device gets no push: %v", code, e.calls)
		}
		if got := phoneTitle(devs[0]); (devs[0].ID == "a") != strings.HasSuffix(got, "needs re-pair") {
			t.Errorf("title %q", got)
		}
	}
}

func TestPushRateLimitBacksOffPerDevice(t *testing.T) {
	e := newPushEnv(t, "a", "b")
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	e.p.now = func() time.Time { return now }
	e.reply = func(d Device) *http.Response {
		if d.ID == "a" {
			return respond(429, map[string]string{"Retry-After": "120"})
		}
		return respond(201, nil)
	}
	e.p.Push(pushActions(1), 1, false, true)
	e.p.Wait()
	now = now.Add(time.Minute)
	e.p.Push(pushActions(1), 1, false, true)
	e.p.Wait()
	if e.calls["a"] != 1 || e.calls["b"] != 2 {
		t.Errorf("calls = %v", e.calls)
	}
	now = now.Add(2 * time.Minute)
	e.p.Push(pushActions(1), 1, false, true)
	e.p.Wait()
	if e.calls["a"] != 2 {
		t.Errorf("a must get a push after the wait: %v", e.calls)
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := map[string]time.Duration{
		"30":                    30 * time.Second,
		"":                      defaultBackoff,
		"soon":                  defaultBackoff,
		"-5":                    0,
		"999999":                maxRetryAfter,
		"9999999999":            maxRetryAfter,
		"99999999999999999999":  maxRetryAfter,
		"-99999999999999999999": 0,
		http.TimeFormat:         0,
		now.Add(90 * time.Second).UTC().Format(http.TimeFormat): 90 * time.Second,
	}
	for in, want := range cases {
		if got := retryAfter(in, now); got != want {
			t.Errorf("retryAfter(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestPushOtherErrorsKeepDevice(t *testing.T) {
	for _, code := range []int{413, 400, 500} {
		e := newPushEnv(t, "a")
		e.reply = func(Device) *http.Response { return respond(code, nil) }
		e.p.Push(pushActions(1), 1, false, true)
		e.p.Wait()
		devs, _ := e.store.List()
		if len(devs) != 1 || devs[0].NeedsRepair {
			t.Errorf("%d: device = %+v", code, devs)
		}
	}
}

func TestPushBoundsConcurrency(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e", "f", "g", "h"}
	e := newPushEnv(t, ids...)
	var mu sync.Mutex
	cur, peak := 0, 0
	e.p.send = func(context.Context, []byte, PushSubscription, *webpush.Options) (*http.Response, error) {
		mu.Lock()
		cur++
		peak = max(peak, cur)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		cur--
		mu.Unlock()
		return respond(201, nil), nil
	}
	e.p.Push(pushActions(1), 1, false, true)
	e.p.Wait()
	if peak > pushConcurrency || peak < 2 {
		t.Errorf("peak = %d", peak)
	}
}

func TestPushDoesNotBlockTheCaller(t *testing.T) {
	e := newPushEnv(t, "a")
	release := make(chan struct{})
	e.p.send = func(context.Context, []byte, PushSubscription, *webpush.Options) (*http.Response, error) {
		<-release
		return respond(201, nil), nil
	}
	done := make(chan struct{})
	go func() { e.p.Push(pushActions(1), 1, false, true); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Push blocked")
	}
	close(release)
	e.p.Wait()
}

// The real library sends to a local server: the request is encrypted and
// carries the TTL, the urgency and a VAPID header with a URL subject.
func TestPushRealRequest(t *testing.T) {
	var got *http.Request
	var size int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		buf := make([]byte, 8192)
		size, _ = r.Body.Read(buf)
		w.WriteHeader(201)
	}))
	defer srv.Close()
	e := newPushEnv(t)
	e.store.Add(Device{ID: "a", Key: newDeviceKey(), Push: testSub(t, srv.URL+"/secret-path")})
	e.p.send = sendWebPush
	e.p.Push(pushActions(2), 2, false, true)
	e.p.Wait()
	if got == nil {
		t.Fatal("no request")
	}
	h := got.Header
	if h.Get("TTL") != "14400" || h.Get("Urgency") != "high" || h.Get("Content-Encoding") != "aes128gcm" {
		t.Errorf("headers = %v", h)
	}
	if !strings.HasPrefix(h.Get("Authorization"), "vapid t=") {
		t.Errorf("authorization = %q", h.Get("Authorization"))
	}
	if size == 0 || size > 4096 {
		t.Errorf("body is %d bytes", size)
	}
}

func TestPushHostAndStripURL(t *testing.T) {
	if got := pushHost("https://fcm.example.invalid/wpush/v2/secret"); got != "fcm.example.invalid" {
		t.Errorf("host = %q", got)
	}
	_, err := http.Get("http://127.0.0.1:1/secret-path")
	if err == nil {
		t.Skip("a server listens on port 1")
	}
	if strings.Contains(stripURL(err).Error(), "secret-path") {
		t.Errorf("error holds the URL: %v", stripURL(err))
	}
}

func TestPushAtIsTheSnapshotTime(t *testing.T) {
	e := newPushEnv(t, "a")
	var msg []byte
	e.p.send = func(_ context.Context, m []byte, _ PushSubscription, _ *webpush.Options) (*http.Response, error) {
		e.mu.Lock()
		msg = m
		e.mu.Unlock()
		return respond(201, nil), nil
	}
	e.p.now = func() time.Time { return time.Unix(1700009999, 0) } // later than the poll
	poll := time.Unix(1700000000, 0)
	e.p.PushAt(pushActions(1), 1, false, true, poll)
	e.p.Wait()
	var got pushPayload
	if err := json.Unmarshal(msg, &got); err != nil || got.At != poll.Unix() {
		t.Fatalf("at = %d, want %d (%v)", got.At, poll.Unix(), err)
	}
	if sn := buildListSnapshot(pushActions(1), poll, false); sn.At != got.At {
		t.Fatalf("list at %d differs from push at %d", sn.At, got.At)
	}
}
