package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
)

const (
	pushVersion = 1

	// pushBudget is the most JSON bytes in one payload. The push services
	// accept 4096 bytes, and encryption adds about 100.
	pushBudget = 3500

	// pushTTL is how long the push service holds a push for a phone that is
	// offline. After some hours a honk is old news, and the app shows the
	// list on open.
	pushTTL = 4 * 60 * 60

	pushTimeout     = 20 * time.Second
	pushConcurrency = 4
	maxRetryAfter   = time.Hour
	defaultBackoff  = time.Minute
)

// pushPR is one PR in a push.
type pushPR struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Title  string `json:"title"`
	URL    string `json:"url"`
	Kind   Kind   `json:"kind"`
}

// pushPayload is the plain text of one Web Push. The service worker reads
// it. A push holds the new PRs only. The full list comes over NATS.
type pushPayload struct {
	V     int      `json:"v"`
	Title string   `json:"title"`
	Body  string   `json:"body"`
	URL   string   `json:"url,omitempty"` // set for one PR; a batch has none
	Count int      `json:"count"`         // PRs that wait on you
	At    int64    `json:"at"`            // snapshot time, Unix seconds
	PRs   []pushPR `json:"prs"`
}

// buildPush writes the payload for a batch of actions. It drops PRs from
// the end until the JSON fits the budget, and keeps the count.
func buildPush(as []Action, waiting int, reminder bool, at time.Time) ([]byte, error) {
	n := BuildNotification(as, reminder)
	p := pushPayload{V: pushVersion, Title: n.Title, Body: n.Body, URL: n.URL, Count: waiting, At: at.Unix()}
	for _, a := range as {
		p.PRs = append(p.PRs, pushPR{a.Repo, a.Number, a.Title, a.URL, a.Kind})
	}
	for {
		raw, err := json.Marshal(p)
		if err != nil || len(raw) <= pushBudget || len(p.PRs) == 0 {
			return raw, err
		}
		p.PRs = p.PRs[:len(p.PRs)-1]
	}
}

// sendFunc sends one encrypted push. Tests replace it.
type sendFunc func(ctx context.Context, msg []byte, sub PushSubscription, o *webpush.Options) (*http.Response, error)

func sendWebPush(ctx context.Context, msg []byte, sub PushSubscription, o *webpush.Options) (*http.Response, error) {
	s := &webpush.Subscription{Endpoint: sub.Endpoint, Keys: webpush.Keys{P256dh: sub.P256dh, Auth: sub.Auth}}
	return webpush.SendNotificationWithContext(ctx, msg, s, o)
}

// pusher sends each alert to every paired phone. It never blocks its caller.
type pusher struct {
	store   *deviceStore
	send    sendFunc
	changed func() // called after a device is flagged
	now     func() time.Time

	sem chan struct{}
	wg  sync.WaitGroup

	mu    sync.Mutex
	until map[string]time.Time // device ID -> no push before this time
}

func newPusher(store *deviceStore, changed func()) *pusher {
	return &pusher{
		store: store, send: sendWebPush, changed: changed, now: time.Now,
		sem: make(chan struct{}, pushConcurrency), until: map[string]time.Time{},
	}
}

// Push sends the alert to each paired phone in the background. A honk is
// urgent. A chirp or a reminder is not.
func (p *pusher) Push(as []Action, waiting int, reminder, honk bool) {
	if p != nil {
		p.PushAt(as, waiting, reminder, honk, p.now())
	}
}

// PushAt is Push with the snapshot time of the poll that made the alert. The
// payload's at is this time, the same value as the list's at.
func (p *pusher) PushAt(as []Action, waiting int, reminder, honk bool, now time.Time) {
	if p == nil || len(as) == 0 {
		return
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		p.fanOut(as, waiting, reminder, honk, now)
	}()
}

// Wait returns when every push in flight has ended.
func (p *pusher) Wait() { p.wg.Wait() }

// WaitFor waits for the pushes in flight, but not longer than max. It tells
// whether they all ended.
func (p *pusher) WaitFor(max time.Duration) bool {
	if p == nil {
		return true
	}
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(max):
		return false
	}
}

func (p *pusher) fanOut(as []Action, waiting int, reminder, honk bool, now time.Time) {
	devs, err := p.store.List()
	if err != nil || len(devs) == 0 {
		return
	}
	v, err := p.store.VAPID()
	if err != nil {
		slog.Warn("push: no VAPID key", "err", err)
		return
	}
	msg, err := buildPush(as, waiting, reminder, now)
	if err != nil {
		slog.Warn("push: build payload", "err", err)
		return
	}
	urgency := webpush.UrgencyNormal
	if honk {
		urgency = webpush.UrgencyHigh
	}
	opts := &webpush.Options{
		Subscriber:      vapidSubject,
		VAPIDPublicKey:  v.Public,
		VAPIDPrivateKey: v.PrivateKey(),
		TTL:             pushTTL,
		Urgency:         urgency,
	}
	var wg sync.WaitGroup
	for _, d := range devs {
		if d.NeedsRepair || p.backedOff(d.ID, now) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.sendOne(d, msg, opts)
		}()
	}
	wg.Wait()
}

func (p *pusher) backedOff(id string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return now.Before(p.until[id])
}

func (p *pusher) sendOne(d Device, msg []byte, o *webpush.Options) {
	select {
	case p.sem <- struct{}{}:
		defer func() { <-p.sem }()
	case <-time.After(pushTimeout):
		slog.Warn("push: gave up waiting for a free slot", "device", d.ID)
		return
	}
	// The send time starts when the slot is free, so the wait does not use it.
	ctx, cancel := context.WithTimeout(context.Background(), pushTimeout)
	defer cancel()
	host := pushHost(d.Push.Endpoint)
	// The options hold the keys, and the library does not change them.
	resp, err := p.send(ctx, msg, d.Push, o)
	if err != nil {
		slog.Warn("push: send failed", "device", d.ID, "host", host, "err", stripURL(err))
		return
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode < 300:
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		p.markGone(d, host)
	case resp.StatusCode == http.StatusRequestEntityTooLarge:
		slog.Warn("push: payload too large", "device", d.ID, "host", host, "bytes", len(msg))
	case resp.StatusCode == http.StatusTooManyRequests:
		wait := retryAfter(resp.Header.Get("Retry-After"), p.now())
		p.mu.Lock()
		p.until[d.ID] = p.now().Add(wait)
		p.mu.Unlock()
		slog.Warn("push: rate limited", "device", d.ID, "host", host, "wait", wait)
	default:
		slog.Warn("push: refused", "device", d.ID, "host", host, "status", resp.StatusCode)
	}
}

func (p *pusher) markGone(d Device, host string) {
	slog.Warn("push: subscription is gone, the phone needs to pair again", "device", d.ID, "host", host)
	changed, err := p.store.MarkNeedsRepair(d.ID)
	if err != nil {
		slog.Warn("push: flag device", "err", err)
		return
	}
	if changed && p.changed != nil {
		p.changed()
	}
}

// retryAfter reads a Retry-After header: seconds or an HTTP date. A missing
// or bad value gives a default wait. The wait has a cap.
func retryAfter(h string, now time.Time) time.Duration {
	d := defaultBackoff
	if n, err := strconv.ParseInt(h, 10, 64); err == nil || errors.Is(err, strconv.ErrRange) {
		// Clamp before the multiply, which can overflow.
		d = time.Duration(min(max(n, 0), int64(maxRetryAfter/time.Second))) * time.Second
	} else if t, err := http.ParseTime(h); err == nil {
		d = t.Sub(now)
	}
	return min(max(d, 0), maxRetryAfter)
}

// pushHost gives the host of a push endpoint. The path holds the secret.
func pushHost(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Host
}

// stripURL removes the request URL from a client error, since it holds the
// endpoint.
func stripURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}
