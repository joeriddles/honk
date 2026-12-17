package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// Message types on the device subject. The phone sends a request, and the
// Mac answers it with a sealed reply. web/src/mobile/listlink.ts is the
// other side.
//
//   - list: the phone asks for the last snapshot. The reply is type list
//     with a listSnapshot, or list.none when honk has not polled yet. A body
//     {"refresh":true} (a pull on the phone) first makes honk poll GitHub.
//   - push.update: the phone sends its new PushSubscription. The reply is
//     push.ok or push.error.
//
// After each poll, the Mac also publishes the snapshot, sealed with each
// device key, on the list subject of the device. The page subscribes while it is open.
const (
	typeList       = "list"
	typeListNone   = "list.none"
	typePushUpdate = "push.update"
	typePushOK     = "push.ok"
	typePushError  = "push.error"

	listVersion = 1

	// maxListPRs caps the rows of one snapshot, so it stays far below the
	// NATS payload limit. Count still holds the full number.
	maxListPRs = 200

	listConnectWait = 10 * time.Second

	// pullPollGap is the least time between two polls that phones ask for.
	pullPollGap = 30 * time.Second
	// pullPollWait caps how long a phone waits for such a poll. The phone
	// waits a little longer.
	pullPollWait = 20 * time.Second
)

type listStack struct {
	Number   int `json:"number"`
	Position int `json:"position"`
	Size     int `json:"size"`
}

// listPR is one row of the phone's list. It has the fields that the menu
// row shows.
type listPR struct {
	Repo     string     `json:"repo"`
	Number   int        `json:"number"`
	Title    string     `json:"title"`
	URL      string     `json:"url"`
	Kind     Kind       `json:"kind"`
	Icon     string     `json:"icon"`
	Incoming bool       `json:"incoming"`
	Approved bool       `json:"approved,omitempty"`
	Slow     bool       `json:"slow,omitempty"`
	Since    int64      `json:"since,omitempty"` // Unix seconds: when it began to wait
	Stack    *listStack `json:"stack,omitempty"`
}

// listSnapshot is what honk shows in the menu after its last poll.
type listSnapshot struct {
	V           int      `json:"v"`
	At          int64    `json:"at"`    // poll time, Unix seconds
	Count       int      `json:"count"` // PRs that wait on you, as the badge shows
	GroupByRepo bool     `json:"group_by_repo"`
	PRs         []listPR `json:"prs"`
}

// buildListSnapshot turns the actions of the menu into a snapshot.
func buildListSnapshot(as []Action, at time.Time, byRepo bool) listSnapshot {
	s := listSnapshot{V: listVersion, At: at.Unix(), Count: len(as), GroupByRepo: byRepo, PRs: []listPR{}}
	for _, a := range as[:min(len(as), maxListPRs)] {
		p := listPR{
			Repo: a.Repo, Number: a.Number, Title: clip(a.Title, 200), URL: a.URL, Kind: a.Kind,
			Icon: kindIcon[a.Kind], Incoming: a.Incoming,
			Approved: a.Approved && a.Kind != KindMerge, Slow: a.Slow(at),
		}
		start := a.CreatedAt
		if a.Incoming {
			start = a.WaitSince
		}
		if !start.IsZero() {
			p.Since = start.Unix()
		}
		if a.Stack.Number != 0 {
			p.Stack = &listStack{a.Stack.Number, a.Stack.Position, a.Stack.Size}
		}
		s.PRs = append(s.PRs, p)
	}
	return s
}

// lister serves the PR list to paired phones. It answers a request from
// the last snapshot. Only a request with the refresh flag can make honk poll.
type lister struct {
	link   *natsLink
	store  *deviceStore
	source func() (listSnapshot, bool) // false before the first poll
	// changed runs after a device changes.
	changed     func()
	connectWait time.Duration
	// pollNow waits for a poll of GitHub that ends after the call. Nil means
	// that a phone cannot ask for a poll.
	pollNow func(ctx context.Context) error
	now     func() time.Time
	pollGap time.Duration
	pollMax time.Duration

	pullMu   sync.Mutex
	pullBusy chan struct{} // open while a phone-asked poll runs
	pullLast time.Time     // start of the last phone-asked poll

	syncMu sync.Mutex // one sync at a time
	epoch  atomic.Int64
	mu     sync.Mutex // guards subs
	subs   map[string]listSub
}

// listSub is the subscription of one device, with the connection it uses.
type listSub struct {
	unsub func()
	conn  int
}

func newLister(link *natsLink, store *deviceStore, source func() (listSnapshot, bool), changed func()) *lister {
	return &lister{link: link, store: store, source: source, changed: changed, connectWait: listConnectWait, now: time.Now, pollGap: pullPollGap, pollMax: pullPollWait, subs: map[string]listSub{}}
}

// Sync subscribes to the subject of each paired device and drops the
// subscription of an unpaired one. It runs in the background, since the link
// may need time to connect. Call it after devices change.
func (l *lister) Sync() {
	if l == nil {
		return
	}
	go l.sync()
}

// Reset drops every subscription, so the next Sync subscribes again. honk
// calls it when the NATS account changes. It does not wait for a Sync that
// runs: that Sync stops at its next step.
func (l *lister) Reset() {
	if l == nil {
		return
	}
	l.epoch.Add(1)
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, s := range l.subs {
		s.unsub()
		delete(l.subs, id)
	}
}

// drop removes each subscription that match says to remove.
func (l *lister) drop(match func(id string, s listSub) bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, s := range l.subs {
		if match(id, s) {
			s.unsub()
			delete(l.subs, id)
		}
	}
}

func (l *lister) sync() {
	l.syncMu.Lock()
	defer l.syncMu.Unlock()
	epoch := l.epoch.Load()
	devs, err := l.store.List()
	if err != nil {
		slog.Warn("list devices for the phone list", "err", err)
	}
	ids := map[string]bool{}
	for _, d := range devs {
		ids[d.ID] = true
	}
	l.drop(func(id string, _ listSub) bool { return !ids[id] })
	if len(devs) == 0 {
		return
	}
	if !l.waitLink(epoch) {
		if l.epoch.Load() == epoch {
			slog.Warn("the phone list waits for a NATS link that is not open")
		}
		return
	}
	acct, conn, err := l.link.session()
	if err != nil {
		return
	}
	l.drop(func(_ string, s listSub) bool { return s.conn != conn })
	var want []Device
	for _, d := range devs {
		if l.usable(acct, d) {
			want = append(want, d)
		} else {
			l.drop(func(id string, _ listSub) bool { return id == d.ID })
		}
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	for _, d := range want {
		if l.epoch.Load() != epoch {
			return
		}
		if _, ok := l.subs[d.ID]; ok {
			continue
		}
		unsub, err := l.link.Subscribe(d.Subject, d.Key, func(env Envelope, reply Reply) { l.handle(d, env, reply) })
		if err != nil {
			slog.Warn("subscribe a phone", "device", d.ID, "err", err)
			continue
		}
		if _, now, err := l.link.session(); err != nil || now != conn {
			unsub()
			return
		}
		l.subs[d.ID] = listSub{unsub, conn}
	}
}

// usable tells if the device has a subject under the user of the link. If
// not, the phone cannot reach this Mac, so honk flags it for a new pairing.
func (l *lister) usable(acct natsAccount, d Device) bool {
	if acct.ownsDevice(d) {
		return true
	}
	slog.Warn("a phone is paired under another NATS user", "device", d.ID, "subject", d.Subject)
	if found, err := l.store.MarkNeedsRepair(d.ID); err != nil {
		slog.Warn("flag a phone for a new pairing", "device", d.ID, "err", err)
	} else if found && l.changed != nil {
		l.changed()
	}
	return false
}

// waitLink waits for an open link. A Reset ends the wait.
func (l *lister) waitLink(epoch int64) bool {
	deadline := time.Now().Add(l.connectWait)
	for l.epoch.Load() == epoch {
		if _, _, err := l.link.session(); err == nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

func (l *lister) handle(d Device, env Envelope, reply Reply) {
	switch env.Type {
	case typeList:
		if l.pollNow != nil && wantsRefresh(env.Body) {
			// The poll may take long. The subscription runs this handler
			// in one goroutine, so it must not wait here.
			go func() {
				l.refresh()
				l.sendList(reply)
			}()
			return
		}
		l.sendList(reply)
	case typePushUpdate:
		l.pushUpdate(d, env, reply)
	}
}

func (l *lister) sendList(reply Reply) {
	snap, ok := l.source()
	if !ok {
		l.send(reply, typeListNone, nil)
		return
	}
	l.send(reply, typeList, snap)
}

// wantsRefresh tells if the body of a list request has the refresh flag.
// A request without a body, or with a body that does not read, has none.
func wantsRefresh(body json.RawMessage) bool {
	var b struct {
		Refresh bool `json:"refresh"`
	}
	return len(body) > 0 && json.Unmarshal(body, &b) == nil && b.Refresh
}

// refresh makes honk poll GitHub for a phone and waits for the poll, up to
// pollMax. A poll that phones asked for within pollGap, or that fails, or
// that takes too long, leaves the last snapshot. Phones that ask during a
// poll wait for that poll.
func (l *lister) refresh() {
	l.pullMu.Lock()
	if busy := l.pullBusy; busy != nil {
		l.pullMu.Unlock()
		<-busy
		return
	}
	if now := l.now(); !l.pullLast.IsZero() && now.Sub(l.pullLast) < l.pollGap {
		l.pullMu.Unlock()
		return
	}
	busy := make(chan struct{})
	l.pullBusy = busy
	l.pullLast = l.now()
	l.pullMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), l.pollMax)
	defer cancel()
	err := l.pollNow(ctx)
	if err != nil {
		slog.Info("a phone asked for a poll that did not finish", "err", err)
	}
	l.pullMu.Lock()
	l.pullBusy = nil
	l.pullMu.Unlock()
	close(busy)
}

func (l *lister) send(reply Reply, typ string, body any) {
	if err := reply(typ, body); err != nil {
		slog.Debug("reply to a phone", "type", typ, "err", err)
	}
}

// pushUpdate saves the new push subscription of the device that sent it.
// The device key opened the message, so the sender is that device.
func (l *lister) pushUpdate(d Device, env Envelope, reply Reply) {
	var sub PushSubscription
	if err := json.Unmarshal(env.Body, &sub); err != nil || sub.check() != nil {
		slog.Info("push update refused", "device", d.ID)
		l.send(reply, typePushError, nil)
		return
	}
	found, err := l.store.UpdatePush(d.ID, sub)
	if err != nil || !found {
		slog.Warn("save push update", "device", d.ID, "found", found, "err", err)
		l.send(reply, typePushError, nil)
		return
	}
	slog.Info("phone sent a new push subscription", "device", d.ID)
	l.send(reply, typePushOK, nil)
	if l.changed != nil {
		l.changed()
	}
}

// Publish sends the snapshot to each paired phone. It does nothing when the
// link is down, and it never opens the link.
func (l *lister) Publish() {
	if l == nil {
		return
	}
	acct, _, err := l.link.session()
	if err != nil {
		return
	}
	snap, ok := l.source()
	if !ok {
		return
	}
	devs, err := l.store.List()
	if err != nil {
		return
	}
	for _, d := range devs {
		if !l.usable(acct, d) {
			continue
		}
		if err := l.link.Publish(d.Subject+".list", d.Key, typeList, snap); err != nil {
			slog.Debug("publish the list", "device", d.ID, "err", err)
		}
	}
}
