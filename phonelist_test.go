package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

type listEnv struct {
	mac, phone *natsLink
	store      *deviceStore
	lister     *lister
	dev        Device
	reads      atomic.Int32 // calls of the snapshot source
	snap       atomic.Pointer[listSnapshot]
	changed    atomic.Int32
}

func newListEnv(t *testing.T) *listEnv {
	t.Helper()
	s := startNATS(t, 0)
	e := &listEnv{mac: testLink(s), phone: testLink(s), store: testDevices(t)}
	t.Cleanup(e.mac.Close)
	t.Cleanup(e.phone.Close)
	e.dev = testDevice("dev1")
	e.dev.Subject = testAcct.deviceSubject("dev1")
	e.dev.NeedsRepair = true
	if err := e.store.Add(e.dev); err != nil {
		t.Fatal(err)
	}
	e.lister = newLister(e.mac, e.store, func() (listSnapshot, bool) {
		e.reads.Add(1)
		sn := e.snap.Load()
		if sn == nil {
			return listSnapshot{}, false
		}
		return *sn, true
	}, func() { e.changed.Add(1) })
	e.mac.SetDevices(1)
	openLink(t, e.phone)
	e.lister.sync()
	return e
}

func (e *listEnv) request(key []byte, typ string, body any) (Envelope, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 700*time.Millisecond)
	defer cancel()
	return e.phone.Request(ctx, testAcct.deviceSubject("dev1"), key, typ, body)
}

func sampleActions(now time.Time) []Action {
	return []Action{
		{Kind: KindReview, URL: "https://github.com/acme/app/pull/7", Repo: "acme/app", Number: 7, Title: "Add a thing", Incoming: true, WaitSince: now.Add(-4 * 24 * time.Hour)},
		{Kind: KindMerge, URL: "https://github.com/acme/app/pull/9", Repo: "acme/app", Number: 9, Title: "Mine", Approved: true, CreatedAt: now.Add(-time.Hour), Stack: Stack{Number: 3, Position: 1, Size: 2}},
	}
}

func TestListRequestGetsTheSnapshot(t *testing.T) {
	e := newListEnv(t)
	if r, err := e.request(e.dev.Key, typeList, nil); err != nil || r.Type != typeListNone {
		t.Fatalf("before the first poll: %+v, %v", r, err)
	}
	now := time.Now()
	sn := buildListSnapshot(sampleActions(now), now, true)
	e.snap.Store(&sn)
	r, err := e.request(e.dev.Key, typeList, nil)
	if err != nil || r.Type != typeList {
		t.Fatalf("reply = %+v, %v", r, err)
	}
	var got listSnapshot
	if err := json.Unmarshal(r.Body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Count != 2 || !got.GroupByRepo || len(got.PRs) != 2 || got.At != now.Unix() {
		t.Fatalf("snapshot = %+v", got)
	}
	a, b := got.PRs[0], got.PRs[1]
	if !a.Incoming || !a.Slow || a.Icon != kindIcon[KindReview] || a.Since == 0 {
		t.Fatalf("incoming row = %+v", a)
	}
	if b.Approved || b.Stack == nil || b.Stack.Size != 2 {
		t.Fatalf("merge row = %+v (a merge row is not marked approved)", b)
	}
	// The lister has only a snapshot source, so a request cannot poll. Each
	// request reads it once.
	if e.reads.Load() != 2 {
		t.Fatalf("source reads = %d, want 2", e.reads.Load())
	}
}

func TestListRequestWithAnotherKeyIsDropped(t *testing.T) {
	e := newListEnv(t)
	now := time.Now()
	sn := buildListSnapshot(sampleActions(now), now, false)
	e.snap.Store(&sn)
	if r, err := e.request(newDeviceKey(), typeList, nil); err == nil {
		t.Fatalf("a request with another key got %+v", r)
	}
}

func TestListCapsRows(t *testing.T) {
	var as []Action
	for i := range maxListPRs + 20 {
		as = append(as, Action{Kind: KindReview, URL: "https://github.com/a/b/pull/1", Repo: "a/b", Number: i})
	}
	sn := buildListSnapshot(as, time.Now(), false)
	if len(sn.PRs) != maxListPRs || sn.Count != len(as) {
		t.Fatalf("rows = %d, count = %d", len(sn.PRs), sn.Count)
	}
}

func TestPublishAfterPoll(t *testing.T) {
	e := newListEnv(t)
	got := make(chan Envelope, 2)
	if _, err := e.phone.Subscribe(testAcct.deviceSubject("dev1")+".list", e.dev.Key, func(env Envelope, _ Reply) { got <- env }); err != nil {
		t.Fatal(err)
	}
	e.phone.nc.Flush()

	e.lister.Publish() // no snapshot yet
	now := time.Now()
	sn := buildListSnapshot(sampleActions(now), now, false)
	e.snap.Store(&sn)
	e.lister.Publish()
	select {
	case env := <-got:
		var s listSnapshot
		if err := json.Unmarshal(env.Body, &s); err != nil || env.Type != typeList || s.Count != 2 {
			t.Fatalf("update = %+v %v", env, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no update")
	}
	select {
	case env := <-got:
		t.Fatalf("a second update came: %+v", env)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestPublishLeavesAClosedLinkClosed(t *testing.T) {
	s := startNATS(t, 0)
	mac := testLink(s)
	t.Cleanup(mac.Close)
	store := testDevices(t)
	store.Add(testDevice("dev1"))
	l := newLister(mac, store, func() (listSnapshot, bool) { return listSnapshot{}, true }, nil)
	l.Publish()
	if mac.Connected() || mac.nc != nil {
		t.Fatal("Publish opened the link")
	}
}

func goodPush(endpoint string) PushSubscription {
	b := func(n int) string { return base64.RawURLEncoding.EncodeToString(make([]byte, n)) }
	return PushSubscription{Endpoint: endpoint, P256dh: b(65), Auth: b(16)}
}

func TestPushUpdateSavesTheSubscriptionAndClearsTheFlag(t *testing.T) {
	e := newListEnv(t)
	want := goodPush("https://push.example.com/new")
	r, err := e.request(e.dev.Key, typePushUpdate, want)
	if err != nil || r.Type != typePushOK {
		t.Fatalf("reply = %+v, %v", r, err)
	}
	devs, _ := e.store.List()
	if len(devs) != 1 || devs[0].Push != want || devs[0].NeedsRepair {
		t.Fatalf("device = %+v", devs[0])
	}
	if e.changed.Load() != 1 {
		t.Fatal("the menu did not learn of the change")
	}
}

func TestPushUpdateRefusesABadSubscription(t *testing.T) {
	e := newListEnv(t)
	for _, bad := range []PushSubscription{
		goodPush("http://push.example.com/x"),
		{Endpoint: "https://push.example.com/x", P256dh: "short", Auth: "short"},
	} {
		r, err := e.request(e.dev.Key, typePushUpdate, bad)
		if err != nil || r.Type != typePushError {
			t.Fatalf("reply = %+v, %v", r, err)
		}
	}
	devs, _ := e.store.List()
	if devs[0].Push != e.dev.Push || !devs[0].NeedsRepair {
		t.Fatalf("a bad update changed the device: %+v", devs[0])
	}
}

func TestSyncFollowsPairAndUnpair(t *testing.T) {
	e := newListEnv(t)
	d2 := testDevice("dev2")
	if err := e.store.Add(d2); err != nil {
		t.Fatal(err)
	}
	e.mac.SetDevices(2)
	e.lister.sync()
	if len(e.lister.subs) != 2 {
		t.Fatalf("subs = %d", len(e.lister.subs))
	}
	e.store.Remove("dev1")
	e.mac.SetDevices(1)
	e.lister.sync()
	if _, ok := e.lister.subs["dev1"]; ok || len(e.lister.subs) != 1 {
		t.Fatalf("subs = %v", e.lister.subs)
	}
	if _, err := e.request(e.dev.Key, typeList, nil); err == nil {
		t.Fatal("an unpaired device got an answer")
	}
}

func TestKindIconsMatchTheSharedVector(t *testing.T) {
	var v map[string]struct {
		Icon     string `json:"icon"`
		Incoming bool   `json:"incoming"`
	}
	raw, err := os.ReadFile("testdata/kinds.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v) != len(kindIcon) {
		t.Fatalf("vector has %d kinds, kindIcon has %d", len(v), len(kindIcon))
	}
	for k, icon := range kindIcon {
		if v[string(k)].Icon != icon {
			t.Errorf("icon of %q = %q, vector says %q", k, icon, v[string(k)].Icon)
		}
	}
}

func TestSyncFlagsDevicesUnderAnotherUser(t *testing.T) {
	e := newListEnv(t)
	for id, subject := range map[string]string{"old": "honk.d.old", "other": "honk.u.eve.d.other"} {
		d := testDevice(id)
		d.Subject = subject
		if err := e.store.Add(d); err != nil {
			t.Fatal(err)
		}
	}
	e.mac.SetDevices(3)
	e.lister.sync()
	devs, _ := e.store.List()
	for _, d := range devs {
		if d.ID != "dev1" && !d.NeedsRepair {
			t.Errorf("device %s: NeedsRepair = false", d.ID)
		}
	}
	if len(e.lister.subs) != 1 || e.lister.subs["dev1"].unsub == nil {
		t.Fatalf("subs = %v, want dev1 only", e.lister.subs)
	}
	if e.changed.Load() == 0 {
		t.Fatal("the menu did not learn that phones need a new pairing")
	}
}

func TestPublishSkipsAndFlagsDevicesUnderAnotherUser(t *testing.T) {
	e := newListEnv(t)
	d := testDevice("old")
	d.Subject = "honk.d.old"
	if err := e.store.Add(d); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	sn := buildListSnapshot(sampleActions(now), now, false)
	e.snap.Store(&sn)
	e.lister.Publish()
	devs, _ := e.store.List()
	for _, x := range devs {
		if x.ID == "old" && !x.NeedsRepair {
			t.Fatal("Publish did not flag the stranded device")
		}
	}
}

func TestSyncResubscribesAfterTheConnectionChanges(t *testing.T) {
	e := newListEnv(t)
	// The account swaps without a Reset, as when a Sync runs between the
	// two steps of a change.
	e.mac.SetAccount(e.mac.Account())
	waitFor(t, "reconnect", e.mac.Connected)
	e.lister.sync()
	now := time.Now()
	sn := buildListSnapshot(sampleActions(now), now, false)
	e.snap.Store(&sn)
	r, err := e.request(e.dev.Key, typeList, nil)
	if err != nil || r.Type != typeList {
		t.Fatalf("after a new connection: %+v, %v", r, err)
	}
}

func TestResetDoesNotWaitForSync(t *testing.T) {
	s := startNATS(t, 0)
	mac := testLink(s) // closed: no device count, so the link never opens
	store := testDevices(t)
	if err := store.Add(testDevice("dev1")); err != nil {
		t.Fatal(err)
	}
	l := newLister(mac, store, func() (listSnapshot, bool) { return listSnapshot{}, false }, nil)
	l.connectWait = 30 * time.Second
	done := make(chan struct{})
	go func() { l.sync(); close(done) }()
	time.Sleep(100 * time.Millisecond) // the sync now waits for the link
	start := time.Now()
	l.Reset()
	if d := time.Since(start); d > time.Second {
		t.Fatalf("Reset took %s", d)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the Sync kept waiting after Reset")
	}
}
