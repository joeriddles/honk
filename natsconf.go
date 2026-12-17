package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

const (
	defaultNATSURL = "tls://connect.ngs.global"
	maxNATSBody    = 16 << 10
)

// natsConfig holds the NATS settings that the user changes: the server URL
// and the creds. The URL goes in config.json through saveURL. The creds go in
// the credStore, and nowhere else.
type natsConfig struct {
	store   credStore
	link    *natsLink
	saveURL func(string)
	// reset and changed run after the link swaps its account. They stop
	// and start again what depends on the link.
	reset, changed func()
	checkURL       func(string) error // a test swaps it to allow a local server

	applyMu sync.Mutex // one change at a time, from the store to the link
	mu      sync.Mutex
	url     string
	acct    natsAccount
	err     string // why the saved creds do not work, or ""
}

func newNatsConfig(store credStore, serverURL string, saveURL func(string)) *natsConfig {
	return &natsConfig{store: store, url: serverURL, saveURL: saveURL, checkURL: validNATSURL}
}

// account reads the saved creds and gives the account for the server URL.
// Without good creds the account is not ok, and the link stays off.
func (c *natsConfig) account() natsAccount {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = ""
	c.acct = natsAccount{URL: c.url}
	creds, err := c.store.Load()
	if errors.Is(err, errNoCreds) {
		return c.acct
	}
	if err == nil {
		var acct natsAccount
		if acct, err = parseCreds(c.url, creds); err == nil {
			c.acct = acct
			return acct
		}
	}
	slog.Warn("read the saved NATS creds", "err", err)
	c.err = "honk cannot use the saved creds: " + err.Error()
	return c.acct
}

// validNATSURL accepts a URL when honk can derive the WebSocket address of
// the phone from it.
func validNATSURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil {
		return errors.New("the server URL is not valid")
	}
	if (natsAccount{URL: raw}).wsURL() == "" {
		return errors.New("honk needs a TLS server with WebSocket, such as tls://connect.ngs.global. Use a tls://, wss:// or ws:// URL")
	}
	return nil
}

var errNoNewCreds = errors.New("import a creds file first")

// Set saves the server URL and, when creds is not empty, the creds. With
// no creds, it keeps the saved ones. The link reconnects with the result.
func (c *natsConfig) Set(serverURL string, creds []byte) error {
	serverURL = strings.TrimSpace(serverURL)
	if serverURL == "" {
		serverURL = defaultNATSURL
	}
	if err := c.checkURL(serverURL); err != nil {
		return err
	}
	c.applyMu.Lock()
	defer c.applyMu.Unlock()
	c.mu.Lock()
	if len(strings.TrimSpace(string(creds))) == 0 {
		var err error
		if creds, err = c.store.Load(); err != nil {
			c.mu.Unlock()
			if errors.Is(err, errNoCreds) {
				return errNoNewCreds
			}
			return err
		}
	}
	acct, err := parseCreds(serverURL, creds)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	if err := c.store.Save(creds); err != nil {
		c.mu.Unlock()
		return err
	}
	c.url, c.acct, c.err = serverURL, acct, ""
	c.mu.Unlock()
	if c.saveURL != nil {
		c.saveURL(serverURL)
	}
	slog.Info("nats creds imported", "user", acct.Name, "url", serverURL)
	c.apply(acct)
	return nil
}

// Remove deletes the creds, and so closes the link.
func (c *natsConfig) Remove() error {
	c.applyMu.Lock()
	defer c.applyMu.Unlock()
	c.mu.Lock()
	if err := c.store.Delete(); err != nil {
		c.mu.Unlock()
		return err
	}
	c.err = ""
	acct := natsAccount{URL: c.url}
	c.acct = acct
	c.mu.Unlock()
	slog.Info("nats creds removed")
	c.apply(acct)
	return nil
}

// Load reads the saved creds and gives them to the link. The Keychain may
// ask the user first, so the tray calls Load in the background.
func (c *natsConfig) Load() {
	c.applyMu.Lock()
	defer c.applyMu.Unlock()
	if acct := c.account(); acct.ok() {
		c.apply(acct)
	}
}

// apply runs with applyMu held. The link swaps its account first, so a
// Sync that runs between the steps sees the new account.
func (c *natsConfig) apply(acct natsAccount) {
	if c.link != nil {
		c.link.SetAccount(acct)
	}
	if c.reset != nil {
		c.reset()
	}
	if c.changed != nil {
		c.changed()
	}
}

// natsStatus is the JSON of GET /api/nats. It never holds the creds.
type natsStatus struct {
	URL       string `json:"url"`
	Default   string `json:"defaultUrl"`
	User      string `json:"user,omitempty"`
	Connected bool   `json:"connected"`
	Error     string `json:"error,omitempty"`
}

func (c *natsConfig) status() natsStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	return natsStatus{URL: c.url, Default: defaultNATSURL, User: c.acct.Name, Connected: c.link != nil && c.link.Connected(), Error: c.err}
}

type natsRequest struct {
	URL   string `json:"url"`
	Creds string `json:"creds"`
}

// routes adds the NATS settings API. The Host check is in uiHandler. A
// write also checks the Origin, since it changes the account.
func (c *natsConfig) routes(mux *http.ServeMux, host string) {
	mux.HandleFunc("GET /api/nats", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, c.status())
	})
	mux.HandleFunc("PUT /api/nats", func(w http.ResponseWriter, r *http.Request) {
		if msg := crossSite(r, host); msg != "" {
			http.Error(w, msg, http.StatusForbidden)
			return
		}
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			http.Error(w, "the body must be application/json", http.StatusUnsupportedMediaType)
			return
		}
		var req natsRequest
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxNATSBody))
		if err == nil {
			err = json.Unmarshal(body, &req)
		}
		if err != nil {
			var big *http.MaxBytesError
			if errors.As(err, &big) {
				http.Error(w, "the creds are too big", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := c.Set(req.URL, []byte(req.Creds)); err != nil {
			slog.Info("nats settings refused", "err", err)
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, c.status())
	})
	mux.HandleFunc("DELETE /api/nats", func(w http.ResponseWriter, r *http.Request) {
		if msg := crossSite(r, host); msg != "" {
			http.Error(w, msg, http.StatusForbidden)
			return
		}
		if err := c.Remove(); err != nil {
			slog.Warn("remove nats creds", "err", err)
			http.Error(w, fmt.Sprint("honk cannot remove the creds: ", err), http.StatusInternalServerError)
			return
		}
		writeJSON(w, c.status())
	})
}
