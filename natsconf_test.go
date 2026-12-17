package main

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nkeys"
)

// userCreds makes a creds file for a user with the given name claim. The
// keys are new and belong to no real account.
func userCreds(t *testing.T, name string) []byte {
	t.Helper()
	return userCredsWith(t, name, nil)
}

func userCredsWith(t *testing.T, name string, edit func(*jwt.UserClaims)) []byte {
	t.Helper()
	acct, err := nkeys.CreateAccount()
	if err != nil {
		t.Fatal(err)
	}
	user, err := nkeys.CreateUser()
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := user.PublicKey()
	claims := jwt.NewUserClaims(pub)
	claims.Name = name
	if edit != nil {
		edit(claims)
	}
	token, err := claims.Encode(acct)
	if err != nil {
		t.Fatal(err)
	}
	seed, _ := user.Seed()
	creds, err := jwt.FormatUserConfig(token, seed)
	if err != nil {
		t.Fatal(err)
	}
	return creds
}

func TestParseCredsReadsTheUserName(t *testing.T) {
	creds := userCreds(t, "joe-2")
	a, err := parseCreds("tls://connect.example.invalid", creds)
	if err != nil {
		t.Fatal(err)
	}
	if a.Name != "joe-2" || a.URL != "tls://connect.example.invalid" || !a.ok() {
		t.Fatalf("account = %+v", a)
	}
	token, _ := jwt.ParseDecoratedJWT(creds)
	if string(a.JWT) != token || !strings.HasPrefix(string(a.Seed), "SU") || !bytes.Equal(a.Creds, creds) {
		t.Fatal("the account does not hold the JWT, the seed and the creds")
	}
}

func TestParseCredsRefusesABadName(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"", "no name"},
		{"a.b", "lowercase"},
		{"Joe", "lowercase"},
		{"a b", "lowercase"},
		{"*", "lowercase"},
		{">", "lowercase"},
		{"joe_1", "lowercase"},
		{strings.Repeat("a", 64), "lowercase"},
	} {
		_, err := parseCreds("tls://x", userCreds(t, tc.name))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("name %q: err = %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestParseCredsRefusesJunk(t *testing.T) {
	good := string(userCreds(t, "joe"))
	for name, creds := range map[string]string{
		"empty":   "",
		"text":    "hello",
		"no seed": good[:strings.Index(good, "-----BEGIN USER NKEY SEED")],
		"no jwt":  good[strings.Index(good, "************************* IMPORTANT"):],
	} {
		if _, err := parseCreds("tls://x", []byte(creds)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestJWTUserNameIgnoresTheSignature(t *testing.T) {
	token, _ := jwt.ParseDecoratedJWT(userCreds(t, "joe"))
	parts := strings.Split(token, ".")
	parts[2] = "AAAA"
	if name, err := jwtUserName(strings.Join(parts, ".")); err != nil || name != "joe" {
		t.Fatalf("name = %q, %v", name, err)
	}
	for _, bad := range []string{"", "a.b", "a.!!!.c", "a.e30.c"} {
		if _, err := jwtUserName(bad); err == nil {
			t.Errorf("jwtUserName(%q): no error", bad)
		}
	}
}

func TestSubjectsLiveUnderThePrefix(t *testing.T) {
	a := natsAccount{Name: "joe"}
	if a.prefix() != "honk.u.joe" {
		t.Fatalf("prefix = %q", a.prefix())
	}
	if got := a.deviceSubject("d1"); got != "honk.u.joe.d.d1" {
		t.Errorf("deviceSubject = %q", got)
	}
	if !a.ownsDevice(Device{Subject: "honk.u.joe.d.d1"}) {
		t.Error("ownsDevice refuses its own subject")
	}
	for _, s := range []string{"", "honk.d.d1", "honk.u.eve.d.d1", "honk.u.joe.d.", "honk.u.joe.d.a.b", "honk.u.joe.d.>", "honk.u.joe2.d.d1"} {
		if a.ownsDevice(Device{Subject: s}) {
			t.Errorf("ownsDevice(%q) = true", s)
		}
	}
	p1, p2 := a.pairSubject(), a.pairSubject()
	if !strings.HasPrefix(p1, "honk.u.joe.pair.") || len(p1) == len("honk.u.joe.pair.") || p1 == p2 {
		t.Errorf("pairSubject = %q, %q", p1, p2)
	}
	if a.inboxPrefix() != "honk.u.joe._INBOX." {
		t.Errorf("inboxPrefix = %q", a.inboxPrefix())
	}
}

func TestIsInboxChecksTheOwnPrefix(t *testing.T) {
	a := natsAccount{Name: "joe"}
	for subject, want := range map[string]bool{
		"honk.u.joe._INBOX.abc":     true,
		"honk.u.joe._INBOX.abc.def": true,
		"honk.u.joe._INBOX.":        true,
		"honk._INBOX.abc":           false,
		"_INBOX.abc":                false,
		"honk.u.joe.d.victim":       false,
		"honk.u.joe2._INBOX.abc":    false,
		"honk.u.eve._INBOX.abc":     false,
		"":                          false,
	} {
		if got := a.isInbox(subject); got != want {
			t.Errorf("isInbox(%q) = %v, want %v", subject, got, want)
		}
	}
}

func TestAccountDoesNotPrintItsSecrets(t *testing.T) {
	creds := userCreds(t, "joe")
	a, err := parseCreds("tls://x", creds)
	if err != nil {
		t.Fatal(err)
	}
	seed, token := string(a.Seed), string(a.JWT)
	p := pairPayload{N: a.Name, J: redacted(token), E: redacted(seed)}
	for _, v := range []any{a, p} {
		for _, out := range []string{fmt.Sprintf("%v", v), fmt.Sprintf("%+v", v), fmt.Sprintf("%#v", v)} {
			if strings.Contains(out, seed) || strings.Contains(out, token[:20]) || strings.Contains(out, "BEGIN NATS USER JWT") {
				t.Fatalf("output shows a secret: %s", out)
			}
		}
	}
}

// memStore is a credStore in memory.
type memStore struct {
	mu    sync.Mutex
	creds []byte
	err   error
}

func (m *memStore) Load() ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	if m.creds == nil {
		return nil, errNoCreds
	}
	return bytes.Clone(m.creds), nil
}

func (m *memStore) Save(c []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.creds = bytes.Clone(c)
	return nil
}

func (m *memStore) Delete() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.creds = nil
	return nil
}

func TestNatsConfigStartsFromTheStore(t *testing.T) {
	store := &memStore{}
	c := newNatsConfig(store, defaultNATSURL, nil)
	if a := c.account(); a.ok() || a.URL != defaultNATSURL {
		t.Fatalf("empty store: %+v", a)
	}
	store.creds = userCreds(t, "joe")
	if a := c.account(); !a.ok() || a.Name != "joe" {
		t.Fatalf("saved creds: %+v", a)
	}
	store.creds = []byte("junk")
	if a := c.account(); a.ok() || c.status().Error == "" {
		t.Fatalf("junk creds: %+v, status %+v", a, c.status())
	}
	store.err = fmt.Errorf("keychain locked")
	if a := c.account(); a.ok() || c.status().Error == "" {
		t.Fatalf("store error: %+v", a)
	}
}

func TestNatsConfigSetAndRemove(t *testing.T) {
	store := &memStore{}
	var savedURL string
	c := newNatsConfig(store, defaultNATSURL, func(u string) { savedURL = u })
	var calls []string
	c.reset = func() { calls = append(calls, "reset") }
	c.changed = func() { calls = append(calls, "changed") }
	creds := userCreds(t, "joe")

	if err := c.Set("", nil); err != errNoNewCreds {
		t.Fatalf("Set with no creds and nothing saved = %v", err)
	}
	if err := c.Set("http://x", creds); err == nil {
		t.Fatal("a bad URL was accepted")
	}
	if err := c.Set("", []byte("junk")); err == nil || store.creds != nil {
		t.Fatalf("junk creds: err %v, saved %q", err, store.creds)
	}
	if err := c.Set("", creds); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(store.creds, creds) || savedURL != defaultNATSURL || c.status().User != "joe" {
		t.Fatalf("after Set: saved %v, url %q, status %+v", store.creds != nil, savedURL, c.status())
	}
	if err := c.Set("tls://other.example.invalid", nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(store.creds, creds) || savedURL != "tls://other.example.invalid" || c.status().URL != savedURL {
		t.Fatalf("a new URL with no creds changed the creds: %+v", c.status())
	}
	if err := c.Remove(); err != nil {
		t.Fatal(err)
	}
	if store.creds != nil || c.status().User != "" || c.account().ok() {
		t.Fatal("Remove kept the creds")
	}
	if strings.Join(calls, " ") != "reset changed reset changed reset changed" {
		t.Fatalf("hooks = %v", calls)
	}
}

func TestNatsConfigReconnectsTheLink(t *testing.T) {
	s := startNATS(t, 0)
	l := testLink(s)
	t.Cleanup(l.Close)
	store := &memStore{}
	c := newNatsConfig(store, s.ClientURL(), nil)
	c.checkURL = func(string) error { return nil }
	c.link = l
	l.SetAccount(c.account())
	l.SetDevices(1)
	if _, err := l.conn(); err != errLinkClosed {
		t.Fatalf("no creds: conn err = %v", err)
	}

	if err := c.Set(s.ClientURL(), userCreds(t, "tester")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connect after Set", l.Connected)
	if got := l.Account().Name; got != "tester" {
		t.Fatalf("link account = %q", got)
	}
	if err := c.Remove(); err != nil {
		t.Fatal(err)
	}
	if l.Connected() {
		t.Fatal("the link stayed open after Remove")
	}
	if err := c.Set(s.ClientURL(), userCreds(t, "tester")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "connect again", l.Connected)
}

func TestNatsAPI(t *testing.T) {
	store := &memStore{}
	c := newNatsConfig(store, defaultNATSURL, nil)
	mux := http.NewServeMux()
	c.routes(mux, testHost)
	creds := userCreds(t, "joe")
	seed := string(mustCreds(t, creds).Seed)
	put := func(body string, hdr map[string]string) *httpRec {
		return rec(do(t, mux, "PUT", "/api/nats", body, hdr))
	}

	if r := put(`{"creds":""}`, map[string]string{"Content-Type": "application/json"}); r.code != http.StatusForbidden {
		t.Errorf("no Origin: status %d", r.code)
	}
	if r := put(`{"creds":""}`, map[string]string{"Origin": "http://evil.example", "Content-Type": "application/json"}); r.code != http.StatusForbidden {
		t.Errorf("bad Origin: status %d", r.code)
	}
	if r := put(`{}`, map[string]string{"Origin": "http://" + testHost, "Content-Type": "text/plain"}); r.code != http.StatusUnsupportedMediaType {
		t.Errorf("bad type: status %d", r.code)
	}
	if r := put(`{"creds":"junk"}`, okHeaders); r.code != http.StatusBadRequest || strings.Contains(r.body, "junk") {
		t.Errorf("junk creds: status %d, body %q", r.code, r.body)
	}
	body := fmt.Sprintf(`{"url":"","creds":%q}`, creds)
	r := put(body, okHeaders)
	if r.code != http.StatusOK || !strings.Contains(r.body, `"user":"joe"`) {
		t.Fatalf("PUT: status %d, body %q", r.code, r.body)
	}
	g := rec(do(t, mux, "GET", "/api/nats", "", nil))
	if strings.Contains(r.body+g.body, seed) || strings.Contains(r.body+g.body, "BEGIN") {
		t.Fatal("the API shows the creds")
	}
	if store.creds == nil {
		t.Fatal("PUT did not save the creds")
	}
	if d := rec(do(t, mux, "DELETE", "/api/nats", "", nil)); d.code != http.StatusForbidden {
		t.Errorf("DELETE with no Origin: status %d", d.code)
	}
	d := rec(do(t, mux, "DELETE", "/api/nats", "", okHeaders))
	if d.code != http.StatusOK || store.creds != nil || strings.Contains(d.body, `"user"`) {
		t.Errorf("DELETE: status %d, body %q", d.code, d.body)
	}
}

type httpRec struct {
	code int
	body string
}

func rec(w interface {
	Result() *http.Response
}) *httpRec {
	res := w.Result()
	var b bytes.Buffer
	b.ReadFrom(res.Body)
	return &httpRec{res.StatusCode, b.String()}
}

func mustCreds(t *testing.T, creds []byte) natsAccount {
	t.Helper()
	a, err := parseCreds("tls://x", creds)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestUIServesNatsPage(t *testing.T) {
	h := uiHandler(testHost, nil, nil, testStore(t), nil, newNatsConfig(&memStore{}, defaultNATSURL, nil), nil)
	want, err := webDist.ReadFile("web/dist/nats.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/nats", "/nats/"} {
		w := do(t, h, "GET", path, "", nil)
		if w.Code != http.StatusOK || w.Body.String() != string(want) {
			t.Errorf("GET %s: status %d, body is not nats.html", path, w.Code)
		}
	}
}

func TestParseCredsRefusesABigJWT(t *testing.T) {
	big := userCredsWith(t, "joe", func(c *jwt.UserClaims) { c.Tags.Add(strings.Repeat("x", maxJWT)) })
	if _, err := parseCreds("tls://x", big); err == nil || !strings.Contains(err.Error(), "QR code") {
		t.Fatalf("err = %v", err)
	}
	if _, err := parseCreds("tls://x", userCreds(t, "joe")); err != nil {
		t.Fatalf("a normal JWT: %v", err)
	}
}

func TestNATSURLNeedsAWebSocketAddress(t *testing.T) {
	for _, bad := range []string{"nats://connect.ngs.global", "nats://127.0.0.1:4222", "http://x", "tls://", "wss://u:p@x"} {
		if err := validNATSURL(bad); err == nil {
			t.Errorf("validNATSURL(%q): no error", bad)
		}
	}
	if err := validNATSURL("nats://x"); err == nil || !strings.Contains(err.Error(), "TLS server with WebSocket") || !strings.Contains(err.Error(), "tls://connect.ngs.global") {
		t.Errorf("message = %v", err)
	}
	for _, good := range []string{"tls://connect.ngs.global", "tls://h:4222", "wss://h", "ws://localhost:8080"} {
		if err := validNATSURL(good); err != nil {
			t.Errorf("validNATSURL(%q) = %v", good, err)
		}
	}
	store := &memStore{}
	c := newNatsConfig(store, defaultNATSURL, nil)
	if err := c.Set("nats://connect.ngs.global", userCreds(t, "joe")); err == nil || store.creds != nil {
		t.Fatalf("Set took a nats:// URL: %v", err)
	}
}

func TestNatsConfigSetAndRemoveRace(t *testing.T) {
	creds := userCreds(t, "joe")
	for range 50 {
		store := &memStore{}
		c := newNatsConfig(store, defaultNATSURL, func(string) { time.Sleep(time.Millisecond) })
		c.link = newNatsLink(natsAccount{})
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); c.Set("", creds) }()
		go func() { defer wg.Done(); c.Remove() }()
		wg.Wait()
		saved := store.creds != nil
		if got := c.status().User != ""; got != saved {
			t.Fatalf("status shows a user = %v, the store has creds = %v", got, saved)
		}
		if got := c.link.Account().ok(); got != saved {
			t.Fatalf("link has creds = %v, the store has creds = %v", got, saved)
		}
	}
}

func TestNatsConfigLoadGivesTheSavedCredsToTheLink(t *testing.T) {
	store := &memStore{creds: userCreds(t, "joe")}
	c := newNatsConfig(store, defaultNATSURL, nil)
	c.link = newNatsLink(natsAccount{URL: defaultNATSURL})
	var changed int
	c.changed = func() { changed++ }
	c.Load()
	if c.link.Account().Name != "joe" || changed != 1 {
		t.Fatalf("account %q, changed %d", c.link.Account().Name, changed)
	}
}

func TestNatsAPIRefusesABigBody(t *testing.T) {
	c := newNatsConfig(&memStore{}, defaultNATSURL, nil)
	mux := http.NewServeMux()
	c.routes(mux, testHost)
	body := `{"creds":"` + strings.Repeat("a", maxNATSBody) + `"}`
	if r := rec(do(t, mux, "PUT", "/api/nats", body, okHeaders)); r.code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413", r.code)
	}
}
