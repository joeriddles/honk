package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"
)

// The settings window reads and changes the settings through this API. A
// change is saved and used at once. The API is not on the UI server, so a
// browser cannot reach it: only the window's webview can.

// settingsBackend is what the settings API reads and changes. The tray is
// the real one.
type settingsBackend interface {
	settingsView() settingsView
	saveSettings(Settings)
	unpairPhone(id string) error
	setStartAtLogin(on bool) error
	checkForUpdate() (string, error)
	openPage(page string)
}

// settingsView is the JSON of GET /api/settings.
type settingsView struct {
	Settings Settings    `json:"settings"`
	Orgs     []string    `json:"orgs"` // every org seen since start, and every skipped org
	Phones   []phoneView `json:"phones"`
	Login    *bool       `json:"login,omitempty"` // nil when this OS has no start at login
	Version  string      `json:"version"`
	Updates  bool        `json:"updates"` // false for a dev build, which does not update
}

// phoneView is a paired phone without its keys.
type phoneView struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	PairedAt    time.Time `json:"pairedAt"`
	NeedsRepair bool      `json:"needsRepair,omitempty"`
}

const maxSettingsBody = 16 << 10

// check says why honk refuses s from the settings page. clean fixes a bad
// config.json without a word, but the page must show the fault.
func (s Settings) check() error {
	switch {
	case s.PollMinutes < 1:
		return errors.New("honk must check GitHub at least every minute")
	case s.RemindMinutes < 0:
		return errors.New("the reminder interval cannot be less than 0")
	case s.StaleDays < 0:
		return errors.New("the idle days cannot be less than 0")
	case s.WorkStart < 0 || s.WorkEnd > 24:
		return errors.New("the workday hours must be from 0 to 24")
	case s.WorkStart >= s.WorkEnd:
		return errors.New("the workday must start before it ends")
	}
	for _, d := range s.RemindDays {
		if d < 0 || d > 6 {
			return fmt.Errorf("%d is not a day of the week", d)
		}
	}
	return nil
}

// settingsHandler serves the settings window: the page, the settings API and
// the NATS status. Wails gives it the window's requests, and nothing else
// can send it a request.
func settingsHandler(b settingsBackend, nats *natsConfig) http.Handler {
	dist, _ := fs.Sub(webDist, "web/dist")
	mux := http.NewServeMux()
	mux.Handle("GET /assets/", http.FileServerFS(dist))
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFileFS(w, r, dist, "settings.html")
	})
	if nats != nil {
		mux.HandleFunc("GET /api/nats", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, nats.status())
		})
	}
	settingsRoutes(mux, b)
	return mux
}

func settingsRoutes(mux *http.ServeMux, b settingsBackend) {
	mux.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, b.settingsView())
	})
	// PATCH takes some fields of Settings and keeps the others.
	mux.HandleFunc("PATCH /api/settings", func(w http.ResponseWriter, r *http.Request) {
		if !jsonBody(w, r) {
			return
		}
		s := b.settingsView().Settings
		if err := decodeOne(w, r, &s); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := s.check(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		b.saveSettings(s)
		writeJSON(w, b.settingsView())
	})
	mux.HandleFunc("PUT /api/settings/login", func(w http.ResponseWriter, r *http.Request) {
		if !jsonBody(w, r) {
			return
		}
		var req struct {
			On bool `json:"on"`
		}
		if err := decodeOne(w, r, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := b.setStartAtLogin(req.On); err != nil {
			slog.Warn("start at login", "err", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, b.settingsView())
	})
	mux.HandleFunc("DELETE /api/phones/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := b.unpairPhone(r.PathValue("id")); err != nil {
			slog.Warn("unpair", "err", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, b.settingsView())
	})
	// The window opens the NATS and pairing pages in the browser.
	mux.HandleFunc("POST /api/open", func(w http.ResponseWriter, r *http.Request) {
		if !jsonBody(w, r) {
			return
		}
		var req struct {
			Page string `json:"page"`
		}
		if err := decodeOne(w, r, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Page != "nats" && req.Page != "pair" {
			http.Error(w, "unknown page", http.StatusBadRequest)
			return
		}
		b.openPage(req.Page)
		writeJSON(w, struct{}{})
	})
	mux.HandleFunc("POST /api/update/check", func(w http.ResponseWriter, r *http.Request) {
		next, err := b.checkForUpdate()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		writeJSON(w, map[string]string{"next": next})
	})
}

// jsonBody refuses a body that is not JSON. It gives false when it refused.
func jsonBody(w http.ResponseWriter, r *http.Request) bool {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		http.Error(w, "the body must be application/json", http.StatusUnsupportedMediaType)
		return false
	}
	return true
}

// decodeOne reads exactly one JSON value into v, with no unknown fields.
func decodeOne(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSettingsBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var big *http.MaxBytesError
		if errors.As(err, &big) {
			return errors.New("the body is too big")
		}
		return fmt.Errorf("bad body: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("bad body: more than one value")
	}
	return nil
}

func (t *tray) settingsView() settingsView {
	t.mu.Lock()
	s := t.settings
	s.ExcludeOrgs = append([]string{}, s.ExcludeOrgs...) // the page reads null as an error
	orgs := slices.Clone(s.ExcludeOrgs)
	for o := range t.seenOrgs {
		if !containsFold(orgs, o) {
			orgs = append(orgs, o)
		}
	}
	t.mu.Unlock()
	slices.SortFunc(orgs, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) })

	v := settingsView{Settings: s, Orgs: orgs, Phones: []phoneView{}, Version: version, Updates: t.updater != nil}
	if loginSupported() {
		on := loginEnabled()
		v.Login = &on
	}
	if t.pair != nil {
		devs, err := t.pair.store.List()
		if err != nil {
			slog.Warn("list devices for settings", "err", err)
		}
		for _, d := range devs {
			v.Phones = append(v.Phones, phoneView{ID: d.ID, Name: d.Name, PairedAt: d.PairedAt, NeedsRepair: d.NeedsRepair})
		}
	}
	return v
}

// saveSettings keeps the NATS URL, since the NATS page owns it. It polls
// again when the change affects what honk gets from GitHub.
func (t *tray) saveSettings(next Settings) {
	old := t.settingsNow()
	refetch := old.PollMinutes != next.PollMinutes || old.StaleDays != next.StaleDays ||
		old.TeamHonk != next.TeamHonk || !slices.Equal(old.ExcludeOrgs, next.ExcludeOrgs)
	t.change(func(s *Settings) {
		url := s.NATSURL
		*s = next
		s.NATSURL = url
	}, refetch)
}

func (t *tray) unpairPhone(id string) error {
	if t.pair == nil {
		return errors.New("honk has no phone link")
	}
	return t.pair.Unpair(id)
}

func (t *tray) setStartAtLogin(on bool) error {
	if !loginSupported() {
		return errors.New("start at login works only on macOS")
	}
	if err := setLogin(on); err != nil {
		return err
	}
	slog.Info("start at login", "on", on)
	return nil
}

// checkForUpdate gives the newer version that honk got, or "" when this
// version is the latest.
func (t *tray) checkForUpdate() (string, error) {
	if t.updater == nil {
		return "", errors.New("a dev build does not update")
	}
	return t.checkUpdate()
}

// change applies fn to the settings and saves them. It polls again when the
// change affects what honk gets from GitHub, and otherwise draws the menu again.
func (t *tray) change(fn func(*Settings), refetch bool) {
	t.mu.Lock()
	s := t.settings
	s.RemindDays = slices.Clone(s.RemindDays)
	s.ExcludeOrgs = slices.Clone(s.ExcludeOrgs)
	fn(&s)
	s = s.clean()
	t.settings = s
	t.mu.Unlock()
	if err := s.Save(); err != nil {
		slog.Warn("save settings", "err", err)
	}
	slog.Info("settings changed", "settings", fmt.Sprintf("%+v", s))
	if refetch {
		t.poke()
	} else {
		t.rerender()
	}
}

func (t *tray) settingsNow() Settings {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.settings
}
