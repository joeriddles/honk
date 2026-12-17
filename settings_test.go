package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
)

// fakeSettings is a settingsBackend that keeps the settings in memory.
type fakeSettings struct {
	s       Settings
	saves   int
	login   bool
	unpairs []string
	next    string
	err     error
	opened  []string
}

func (f *fakeSettings) settingsView() settingsView {
	on := f.login
	return settingsView{Settings: f.s, Orgs: []string{}, Phones: []phoneView{}, Login: &on, Version: "1.2.3", Updates: true}
}
func (f *fakeSettings) saveSettings(s Settings)         { f.s = s; f.saves++ }
func (f *fakeSettings) unpairPhone(id string) error     { f.unpairs = append(f.unpairs, id); return f.err }
func (f *fakeSettings) setStartAtLogin(on bool) error   { f.login = on; return f.err }
func (f *fakeSettings) checkForUpdate() (string, error) { return f.next, f.err }
func (f *fakeSettings) openPage(page string)            { f.opened = append(f.opened, page) }

func settingsHandler(t *testing.T, f *fakeSettings) http.Handler {
	return uiHandler(testHost, nil, nil, testStore(t), nil, nil, f)
}

func TestSettingsPatchKeepsOtherFields(t *testing.T) {
	f := &fakeSettings{s: DefaultSettings()}
	h := settingsHandler(t, f)
	w := do(t, h, "PATCH", "/api/settings", `{"poll_minutes":5,"exclude_orgs":["acme"]}`, okHeaders)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if f.s.PollMinutes != 5 || !slices.Equal(f.s.ExcludeOrgs, []string{"acme"}) {
		t.Errorf("settings %+v", f.s)
	}
	if f.s.RemindMinutes != DefaultSettings().RemindMinutes || f.s.WorkEnd != DefaultSettings().WorkEnd {
		t.Errorf("a field that the patch left out changed: %+v", f.s)
	}
	var v settingsView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || v.Settings.PollMinutes != 5 {
		t.Errorf("answer %s (%v)", w.Body, err)
	}
}

func TestSettingsPatchRefusesBadValues(t *testing.T) {
	for _, body := range []string{
		`{"poll_minutes":0}`,
		`{"work_start":18,"work_end":9}`,
		`{"work_end":25}`,
		`{"remind_days":[7]}`,
		`{"stale_days":-1}`,
		`{"nope":1}`,
		`{"poll_minutes":5}{}`,
		`not json`,
	} {
		f := &fakeSettings{s: DefaultSettings()}
		w := do(t, settingsHandler(t, f), "PATCH", "/api/settings", body, okHeaders)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", body, w.Code)
		}
		if f.saves != 0 {
			t.Errorf("%s: honk saved a bad patch", body)
		}
	}
}

func TestSettingsWritesNeedHonkOrigin(t *testing.T) {
	for _, tc := range []struct{ method, path, body string }{
		{"PATCH", "/api/settings", `{"poll_minutes":5}`},
		{"PUT", "/api/settings/login", `{"on":true}`},
		{"DELETE", "/api/phones/a", ""},
		{"POST", "/api/update/check", ""},
	} {
		f := &fakeSettings{s: DefaultSettings()}
		h := settingsHandler(t, f)
		for name, hdr := range map[string]map[string]string{
			"no Origin":    {"Content-Type": "application/json"},
			"other Origin": {"Content-Type": "application/json", "Origin": "http://evil.example"},
		} {
			if w := do(t, h, tc.method, tc.path, tc.body, hdr); w.Code != http.StatusForbidden {
				t.Errorf("%s %s with %s: status %d, want 403", tc.method, tc.path, name, w.Code)
			}
		}
		if f.saves != 0 || f.login || len(f.unpairs) != 0 {
			t.Errorf("%s %s: a refused write changed something", tc.method, tc.path)
		}
	}
}

func TestSettingsLoginUnpairAndUpdate(t *testing.T) {
	f := &fakeSettings{s: DefaultSettings(), next: "v1.3.0"}
	h := settingsHandler(t, f)
	if w := do(t, h, "PUT", "/api/settings/login", `{"on":true}`, okHeaders); w.Code != http.StatusOK || !f.login {
		t.Errorf("login: status %d, on %v", w.Code, f.login)
	}
	if w := do(t, h, "DELETE", "/api/phones/abc", "", okHeaders); w.Code != http.StatusOK || !slices.Equal(f.unpairs, []string{"abc"}) {
		t.Errorf("unpair: status %d, unpairs %v", w.Code, f.unpairs)
	}
	w := do(t, h, "POST", "/api/update/check", "", okHeaders)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"next":"v1.3.0"`) {
		t.Errorf("update: status %d, body %s", w.Code, w.Body)
	}

	f.err = errors.New("offline")
	if w := do(t, h, "POST", "/api/update/check", "", okHeaders); w.Code != http.StatusBadGateway {
		t.Errorf("update fault: status %d, want 502", w.Code)
	}
}

func TestUIServesSettingsPage(t *testing.T) {
	h := settingsHandler(t, &fakeSettings{s: DefaultSettings()})
	for _, path := range []string{"/settings", "/settings/"} {
		w := do(t, h, "GET", path, "", nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "honk settings") {
			t.Errorf("GET %s: status %d", path, w.Code)
		}
	}
}

func TestTraySaveSettingsKeepsNATSURL(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	tr := &tray{settings: DefaultSettings(), refresh: make(chan struct{}, 1)}
	tr.settings.NATSURL = "tls://mine.example"
	next := DefaultSettings()
	next.PollMinutes = 7
	next.NATSURL = "tls://other.example"
	tr.saveSettings(next)
	got := tr.settingsNow()
	if got.PollMinutes != 7 || got.NATSURL != "tls://mine.example" {
		t.Errorf("settings %+v", got)
	}
	select {
	case <-tr.refresh:
	default:
		t.Error("a new poll interval must poll again")
	}
}

func TestTraySettingsViewSendsEmptyLists(t *testing.T) {
	tr := &tray{settings: DefaultSettings()}
	b, err := json.Marshal(tr.settingsView())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"orgs":[]`, `"exclude_orgs":[]`, `"phones":[]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("view %s does not have %s", b, want)
		}
	}
}

func TestSettingsOpenPageOnlyOpensKnownPages(t *testing.T) {
	f := &fakeSettings{s: DefaultSettings()}
	h := settingsHandler(t, f)
	if w := do(t, h, "POST", "/api/open", `{"page":"pair"}`, okHeaders); w.Code != http.StatusOK {
		t.Errorf("pair: status %d", w.Code)
	}
	if w := do(t, h, "POST", "/api/open", `{"page":"https://example.com"}`, okHeaders); w.Code != http.StatusBadRequest {
		t.Errorf("other page: status %d, want 400", w.Code)
	}
	if !slices.Equal(f.opened, []string{"pair"}) {
		t.Errorf("opened %v", f.opened)
	}
}
