package main

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

// rowCount is the size of the fixed pool of menu rows. The app shows or hides
// rows, and does not rebuild the menu, so an open menu does not flicker.
const rowCount = 40

type row struct {
	item *application.MenuItem
	url  string
}

type tray struct {
	state  *State
	sounds *Sounds
	link   *natsLink
	nats   *natsConfig
	pair   *pairer
	push   *pusher
	lists  *lister

	mu       sync.Mutex
	settings Settings
	rows     [rowCount]*row
	seenOrgs map[string]bool // every org seen since start, for the Skip orgs list

	app          *application.App
	icon         *application.SystemTray
	status       *application.MenuItem
	mute         *application.MenuItem
	refresh      chan struct{}
	uiMu         sync.Mutex
	uiURL        string // empty until the first click on Open UI, Open Graph or Settings…; guarded by uiMu
	settingsWin  *application.WebviewWindow
	settingsOnce sync.Once
	settingsSrv  http.Handler

	// The web UI reads the result of the last poll, so it shows what the menu shows.
	snap    *Snapshot
	pollErr error
	actions []Action // what the menu shows, so a settings change can draw it again
	shownAt time.Time
	polled  chan struct{} // closed at the end of each poll
	polling bool          // a poll runs now

	deps  *DepReader
	links *LinkReader
	edits *edgeStore

	updater    *Updater // nil for a dev build
	updateItem *application.MenuItem
	gooseText  string // what follows the goose in the menubar, such as " 2"
	badged     bool   // an update waits, so the goose has a badge
}

func runTray(s Settings) {
	t := &tray{settings: s, seenOrgs: map[string]bool{}, refresh: make(chan struct{}, 1), polled: make(chan struct{}), deps: NewDepReader(), links: NewLinkReader(), edits: newEdgeStore(edgesPath()), updater: NewUpdater()}
	t.app = application.New(application.Options{
		Name:        "honk",
		Description: "honk: PRs that wait on you",
		Mac:         application.MacOptions{ActivationPolicy: application.ActivationPolicyAccessory},
		OnShutdown:  t.onExit,
		// onReady makes t.nats, so the handler reads it at the first request.
		Assets: application.AssetOptions{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.settingsOnce.Do(func() { t.settingsSrv = settingsHandler(t, t.nats) })
			t.settingsSrv.ServeHTTP(w, r)
		})},
	})
	t.icon = t.app.SystemTray.New()
	t.onReady()
	if err := t.app.Run(); err != nil {
		fatal(err)
	}
}

func (t *tray) onReady() {
	t.setGoose("")
	t.icon.SetTooltip("honk: PRs that wait on you")
	initNotify()

	var err error
	if t.state, err = LoadState(); err != nil {
		slog.Warn("load state; start fresh", "err", err)
	}
	if t.sounds, err = WriteSounds(); err != nil {
		slog.Warn("write sounds", "err", err)
	}
	store := newDeviceStore(devicesPath())
	t.nats = newNatsConfig(newCredStore(), t.settings.NATSURL, func(u string) {
		t.change(func(s *Settings) { s.NATSURL = u }, false)
	})
	t.link = startLink(store, natsAccount{URL: t.settings.NATSURL})
	t.nats.link = t.link
	t.lists = newLister(t.link, store, t.listSnapshot, nil)
	t.lists.pollNow = t.pollNow
	t.pair = newPairer(t.link, store, t.lists.Sync)
	t.nats.reset = func() {
		t.pair.Reset()
		t.lists.Reset()
	}
	t.nats.changed = t.lists.Sync
	t.push = newPusher(store, nil)
	t.lists.Sync()

	menu := application.NewMenu()
	for i := range t.rows {
		r := &row{}
		r.item = menu.Add("").SetHidden(true).OnClick(func(*application.Context) {
			t.mu.Lock()
			u := r.url
			t.mu.Unlock()
			if u != "" {
				OpenURL(u)
			}
		})
		t.rows[i] = r
	}
	// Until the first poll ends, the menu says that honk checks GitHub.
	t.rows[0].item.SetLabel("Checking GitHub for your PRs…").SetEnabled(false).SetHidden(false)
	menu.AddSeparator()
	t.status = menu.Add("Not checked yet").SetEnabled(false)
	menu.Add("Open UI").SetTooltip("Show your PRs in the browser").OnClick(func(*application.Context) { t.openUI("") })
	menu.Add("Open Graph").SetTooltip("Show how your PRs depend on each other").OnClick(func(*application.Context) { t.openUI("graph") })
	menu.Add("Refresh now").SetTooltip("Poll GitHub now").OnClick(func(*application.Context) { t.poke() })
	// Wails turns the check mark on or off before it calls OnClick.
	t.mute = menu.AddCheckbox("Mute", t.state.Muted).SetTooltip("No sounds and no notifications").OnClick(func(c *application.Context) {
		t.mu.Lock()
		t.state.Muted = c.IsChecked()
		t.mu.Unlock()
		t.save()
	})
	menu.Add("Settings…").OnClick(func(*application.Context) { t.openSettings() })
	t.addUpdateItem(menu)
	menu.Add("Quit honk").OnClick(func(*application.Context) { t.app.Quit() })
	t.icon.SetMenu(menu)
	openMenu = t.icon.OpenMenu

	// The loops change the menu, so they start when the menu is on the screen.
	// The Keychain may ask the user to allow the read, so it must not hold
	// up the menu.
	t.app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) {
		go t.nats.Load()
		go t.loop()
		go t.updateLoop()
	})
}

// startUI starts the web UI server on the first call. All pages share the
// server, so they share one origin.
func (t *tray) startUI() bool {
	t.uiMu.Lock()
	defer t.uiMu.Unlock()
	if t.uiURL == "" {
		u, err := startUI(t.prList, t.graphInput, t.edits, t.pair, t.nats)
		if err != nil {
			slog.Warn("start ui", "err", err)
			return false
		}
		t.uiURL = u
	}
	return true
}

func (t *tray) openPage(page string) { t.openUI(page) }

// openUI opens the page at path in the browser.
func (t *tray) openUI(path string) {
	if t.startUI() {
		openBrowser(t.uiURL + path)
	}
}

// openSettings shows the settings page in a window of its own. A close
// hides the window, so the next open is fast and keeps its place.
func (t *tray) openSettings() {
	if t.settingsWin == nil {
		t.settingsWin = t.app.Window.NewWithOptions(application.WebviewWindowOptions{
			Name:      "settings",
			Title:     "honk settings",
			URL:       "/",
			Width:     720,
			Height:    820,
			MinWidth:  480,
			MinHeight: 400,
		})
		t.settingsWin.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
			t.settingsWin.Hide()
			e.Cancel()
		})
	}
	t.settingsWin.Show().Focus()
	toFront(t.settingsWin.NativeWindow())
}

// prList is the PR list of the last poll. With refresh, it polls now and waits.
func (t *tray) prList(ctx context.Context, includeIdle, refresh bool) (PRList, error) {
	t.mu.Lock()
	snap, done := t.snap, t.polled
	t.mu.Unlock()
	if refresh || snap == nil {
		if refresh {
			t.poke()
		}
		select {
		case <-done:
		case <-ctx.Done():
			return PRList{}, ctx.Err()
		}
	}
	t.mu.Lock()
	snap, err := t.snap, t.pollErr
	seen := maps.Clone(t.state.Seen)
	t.mu.Unlock()
	if err != nil {
		return PRList{}, err
	}
	if snap == nil {
		return PRList{}, fmt.Errorf("honk did not poll GitHub yet")
	}
	return buildPRList(snap, time.Now(), t.settingsNow().Options(), includeIdle, seen), nil
}

// listSnapshot is the menu list for phones. It reads the last poll and never
// starts one.
func (t *tray) listSnapshot() (listSnapshot, bool) {
	t.mu.Lock()
	as, at, byRepo := t.actions, t.shownAt, t.settings.GroupByRepo
	t.mu.Unlock()
	if at.IsZero() {
		return listSnapshot{}, false
	}
	return buildListSnapshot(as, at, byRepo), true
}

// graphInput is what the graph page shows: the last snapshot and the
// dependency graph. It does not poll.
func (t *tray) graphInput() graphInput {
	t.mu.Lock()
	snap, pollErr, opt := t.snap, t.pollErr, t.settings.Options()
	t.mu.Unlock()
	return graphInput{Snap: snap, Err: pollErr, Deps: t.depGraph(), Opt: opt, Now: time.Now(), Reading: !t.deps.Ran() || !t.links.Ran()}
}

func (t *tray) poke() {
	select {
	case t.refresh <- struct{}{}:
	default:
	}
}

// pollNow waits for a poll that ends after the call. It joins a poll that
// runs now, or else asks the loop for one. It gives the error of that poll.
func (t *tray) pollNow(ctx context.Context) error {
	t.mu.Lock()
	done, running := t.polled, t.polling
	t.mu.Unlock()
	if !running {
		t.poke()
	}
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.pollErr
}

func (t *tray) loop() {
	ctx := context.Background()
	var client *Client
	for {
		if client == nil {
			// Get the token on each failure, so `gh auth login` fixes a running app.
			token, src, err := FindToken(ctx)
			if err != nil {
				t.fail(err)
			} else {
				slog.Info("token found", "source", src)
				client = NewClient(token)
			}
		}
		var err error
		t.mu.Lock()
		t.polling = true
		t.mu.Unlock()
		if client != nil {
			if err = t.poll(ctx, client); err != nil {
				t.fail(err)
				client = nil // a bad token is the usual cause; get a new one
			}
		}
		t.mu.Lock()
		t.pollErr = err
		t.polling = false
		close(t.polled)
		t.polled = make(chan struct{})
		t.mu.Unlock()
		// A new timer each time, so a change of the poll interval works at once.
		timer := time.NewTimer(t.settingsNow().Interval())
		select {
		case <-timer.C:
		case <-t.refresh:
			timer.Stop()
		}
	}
}

func (t *tray) poll(ctx context.Context, c *Client) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	s := t.settingsNow()
	snap, err := c.Fetch(ctx, s.ExcludeOrgs)
	if err != nil {
		return err
	}
	t.mu.Lock()
	snap.KeepMentions(t.snap, s.ExcludeOrgs)
	t.mu.Unlock()
	now := time.Now()
	actions := Decide(snap, now, s.Options())

	t.mu.Lock()
	t.snap = snap
	for _, o := range snap.Orgs() {
		t.seenOrgs[o] = true
	}
	fresh := t.state.Update(actions, now)
	SetWaits(actions, t.state.Seen)
	if t.state.LastAlert.IsZero() {
		t.state.LastAlert = now // the first run after an upgrade does not remind at once
	}
	remind := len(fresh) == 0 && s.Reminder().Due(now, t.state.LastAlert, len(actions))
	if len(fresh) > 0 || remind {
		t.state.LastAlert = now
	}
	muted := t.state.Muted
	t.mu.Unlock()
	t.save()

	slog.Info("poll", "user", snap.Me, "actions", len(actions), "new", len(fresh), "remind", remind, "rate_left", snap.RateRemaining)
	t.render(actions, now)
	go t.lists.Publish()
	t.status.SetLabel(fmt.Sprintf("@%s · checked %s", snap.Me, now.Format("15:04")))
	go t.readDeps(githubDeps{c}, snap)
	go t.readLinks(githubDeps{c}, snap)
	t.pruneEdits(snap, now)

	switch {
	case muted:
	case len(fresh) > 0:
		t.alert(fresh, len(actions), false, s.Options(), now)
	case remind:
		t.alert(actions, len(actions), true, s.Options(), now)
	}
	return nil
}

// pruneEdits drops the edits of PRs that are gone. A snapshot with no PRs
// can come from a fault, so it does not count. Before both readers end a
// run, the graph lacks the PRs that only an edge reaches, so it waits.
func (t *tray) pruneEdits(snap *Snapshot, now time.Time) {
	if len(snapshotPRs(snap)) == 0 || !t.deps.Ran() || !t.links.Ran() {
		return
	}
	if err := t.edits.Prune(presentIDs(t.graphInput()), now); err != nil {
		slog.Warn("prune edges", "err", err)
	}
}

// readDeps reads the dependencies of the PRs in snap. It has its own context
// and returns no error, so it never holds up the menu or fails the poll.
func (t *tray) readDeps(f depFetcher, snap *Snapshot) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.deps.Run(ctx, f, snap, t.depOrgs())
}

// readLinks reads the PR links in the bodies of the PRs in snap, as
// readDeps reads the dependencies.
func (t *tray) readLinks(f linkFetcher, snap *Snapshot) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.links.Run(ctx, f, snap, t.depOrgs())
}

// depOrgs are the orgs whose modules count as dependencies: the orgs seen
// since start, less the orgs that you skip.
func (t *tray) depOrgs() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []string
	for o := range t.seenOrgs {
		if !containsFold(t.settings.ExcludeOrgs, o) {
			out = append(out, o)
		}
	}
	return out
}

// depGraph is the dependency graph for the orgs that count now.
func (t *tray) depGraph() DepGraph {
	return t.deps.Graph().with(t.links.Graph()).ForOrgs(t.depOrgs())
}

// alert makes one sound, one notification and one push to each phone for a
// batch of actions. A honk wins over a chirp. waiting counts all PRs that
// wait on you.
func (t *tray) alert(as []Action, waiting int, reminder bool, opt Options, at time.Time) {
	honk := false
	for _, a := range as {
		if a.Honks(opt) {
			honk = true
			break
		}
	}
	if t.sounds != nil {
		if honk {
			t.sounds.Honk()
		} else {
			t.sounds.Chirp()
		}
	}
	go Notify(as, reminder)
	t.push.PushAt(as, waiting, reminder, honk, at)
}

func (t *tray) fail(err error) {
	slog.Error("poll", "err", err)
	t.setGoose("⚠️")
	msg := err.Error()
	if len(msg) > 80 {
		msg = msg[:80] + "…"
	}
	t.status.SetLabel("Error: " + msg)

	// Before the first poll, the top row still says that honk checks GitHub.
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.snap == nil {
		t.rows[0].item.SetLabel("honk cannot check GitHub. The error is below.")
	}
}

func (t *tray) save() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.state.Save(); err != nil {
		slog.Warn("save state", "err", err)
	}
}

type line struct{ title, url string }

// rerender draws the menu again from the actions of the last poll.
func (t *tray) rerender() {
	t.mu.Lock()
	as, now := t.actions, t.shownAt
	t.mu.Unlock()
	if !now.IsZero() {
		t.render(as, now)
		go t.lists.Publish() // a changed setting changes the list
	}
}

func (t *tray) render(actions []Action, now time.Time) {
	t.mu.Lock()
	t.actions, t.shownAt = actions, now
	byRepo := t.settings.GroupByRepo
	t.mu.Unlock()

	lines := menuLines(actions, now, byRepo)
	if len(lines) > rowCount {
		extra := len(lines) - rowCount + 1
		lines = append(lines[:rowCount-1], line{title: fmt.Sprintf("…and %d more", extra)})
	}

	t.mu.Lock()
	for i, r := range t.rows {
		if i >= len(lines) {
			r.url = ""
			r.item.SetHidden(true)
			continue
		}
		l := lines[i]
		r.url = l.url
		r.item.SetLabel(l.title).SetEnabled(l.url != "").SetHidden(false)
	}
	t.mu.Unlock()

	in := 0
	for _, a := range actions {
		if a.Incoming {
			in++
		}
	}
	if in > 0 {
		t.setGoose(fmt.Sprintf(" %d", in))
	} else {
		t.setGoose("")
	}
}

// menuLines gives the rows of the menu. With byRepo, each section puts the
// PRs of one repo under a repo header, and the rows drop the repo name.
func menuLines(actions []Action, now time.Time, byRepo bool) []line {
	var in, out []Action
	for _, a := range actions {
		if a.Incoming {
			in = append(in, a)
		} else {
			out = append(out, a)
		}
	}

	var lines []line
	section := func(name string, as []Action) {
		if len(as) == 0 {
			return
		}
		lines = append(lines, line{title: fmt.Sprintf("%s (%d)", name, len(as))})
		if !byRepo {
			lines = append(lines, prLines(as, now, "", true)...)
			return
		}
		for _, g := range groupByRepo(as) {
			n := "PR"
			if len(g) > 1 {
				n = "PRs"
			}
			lines = append(lines, line{title: fmt.Sprintf("📁 %s · %d %s", shortRepo(g[0].Repo), len(g), n)})
			lines = append(lines, prLines(g, now, repoIndent, false)...)
		}
	}
	section("Waiting on you", in)
	section("Your PRs", out)
	if len(lines) == 0 {
		lines = append(lines, line{title: "Nothing waits on you 🪿💤"})
	}
	return lines
}

// prLines gives a row for each PR in as, and a header before each stack.
// indent goes before every line. showRepo puts the repo name in the rows.
func prLines(as []Action, now time.Time, indent string, showRepo bool) []line {
	var lines []line
	for i, a := range as {
		if h := stackHeader(as, i, showRepo); h != "" {
			lines = append(lines, line{title: indent + h})
		}
		pad := indent
		if a.Stack.Number != 0 {
			pad += stackIndent
		}
		repo := ""
		if showRepo {
			repo = shortRepo(a.Repo)
		}
		lines = append(lines, line{
			title: fmt.Sprintf("%s%s %s · %s#%d%s  %s%s", pad, kindIcon[a.Kind], a.Kind, repo, a.Number, stackTag(a.Stack), clip(a.Title, 50), marks(a, now)),
			url:   a.URL,
		})
	}
	return lines
}

// groupByRepo splits as into one group for each repo. The groups keep the
// order of the first PR of each repo, and the PRs keep their order.
func groupByRepo(as []Action) [][]Action {
	var groups [][]Action
	at := map[string]int{}
	for _, a := range as {
		i, ok := at[a.Repo]
		if !ok {
			i = len(groups)
			at[a.Repo] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], a)
	}
	return groups
}

// marks gives the signs at the end of a menu row: ✅ when the PR is
// approved, and a turtle with the days when it is slow.
func marks(a Action, now time.Time) string {
	m := ""
	if a.Approved && a.Kind != KindMerge {
		m += " ✅"
	}
	if a.Slow(now) {
		m += fmt.Sprintf(" 🐢%dd", int(a.Age(now).Hours()/24))
	}
	return m
}

// stackIndent moves the PRs of a stack to the right of their stack header,
// and repoIndent moves the PRs of a repo to the right of their repo header.
// The menu font is proportional, so em spaces give a clear indent.
const (
	stackIndent = "\u2003\u2003"
	repoIndent  = "\u2003\u2003"
)

// stackHeader gives the header line for the stack that starts at as[i], or ""
// when as[i] is not the first PR of a stack. showRepo puts the repo name in it.
func stackHeader(as []Action, i int, showRepo bool) string {
	a := as[i]
	k := a.Stack.Key(a.Repo)
	if k == "" || (i > 0 && as[i-1].Stack.Key(as[i-1].Repo) == k) {
		return ""
	}
	if !showRepo {
		return fmt.Sprintf("📚 stack · %d PRs", a.Stack.Size)
	}
	return fmt.Sprintf("📚 %s stack · %d PRs", shortRepo(a.Repo), a.Stack.Size)
}

// stackTag shows the place of a PR in its stack, such as " (2/3)".
func stackTag(s Stack) string {
	if s.Number == 0 {
		return ""
	}
	return fmt.Sprintf(" (%d/%d)", s.Position, s.Size)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}
