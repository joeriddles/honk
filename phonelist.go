package main

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"
)

// Message types on the device subject. The phone sends a request, and the
// Mac answers it with a sealed reply. web/src/mobile/listlink.ts is the
// other side.
//
//   - list: the phone asks for the last snapshot. The reply is type list
//     with a listSnapshot, or list.none when honk has not polled yet.
//   - push.update: the phone sends its new PushSubscription. The reply is
//     push.ok or push.error.
//
// After each poll, the Mac also publishes the snapshot, sealed with each
// device key, on listSubject(id). The page subscribes while it is open.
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
)

// listSubject is where the Mac publishes the snapshot for one device.
func listSubject(id string) string { return deviceSubject(id) + ".list" }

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
// the last snapshot and never polls GitHub.
type lister struct {
	link   *natsLink
	store  *deviceStore
	source func() (listSnapshot, bool) // false before the first poll
	// changed runs after a device changes.
	changed     func()
	connectWait time.Duration

	syncMu sync.Mutex
	subs   map[string]func() // device ID -> unsubscribe
}

func newLister(link *natsLink, store *deviceStore, source func() (listSnapshot, bool), changed func()) *lister {
	return &lister{link: link, store: store, source: source, changed: changed, connectWait: listConnectWait, subs: map[string]func(){}}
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

func (l *lister) sync() {
	l.syncMu.Lock()
	defer l.syncMu.Unlock()
	devs, err := l.store.List()
	if err != nil {
		slog.Warn("list devices for the phone list", "err", err)
	}
	want := map[string]Device{}
	for _, d := range devs {
		want[d.ID] = d
	}
	for id, unsub := range l.subs {
		if _, ok := want[id]; !ok {
			unsub()
			delete(l.subs, id)
		}
	}
	if len(want) == 0 {
		return
	}
	if !l.waitLink() {
		slog.Warn("the phone list waits for a NATS link that is not open")
		return
	}
	for id, d := range want {
		if _, ok := l.subs[id]; ok {
			continue
		}
		unsub, err := l.link.Subscribe(deviceSubject(id), d.Key, func(env Envelope, reply Reply) { l.handle(d, env, reply) })
		if err != nil {
			slog.Warn("subscribe a phone", "device", id, "err", err)
			continue
		}
		l.subs[id] = unsub
	}
}

func (l *lister) waitLink() bool {
	deadline := time.Now().Add(l.connectWait)
	for {
		if _, err := l.link.conn(); err == nil {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (l *lister) handle(d Device, env Envelope, reply Reply) {
	switch env.Type {
	case typeList:
		snap, ok := l.source()
		if !ok {
			l.send(reply, typeListNone, nil)
			return
		}
		l.send(reply, typeList, snap)
	case typePushUpdate:
		l.pushUpdate(d, env, reply)
	}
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
	if l == nil || !l.link.Connected() {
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
		if err := l.link.Publish(listSubject(d.ID), d.Key, typeList, snap); err != nil {
			slog.Debug("publish the list", "device", d.ID, "err", err)
		}
	}
}
