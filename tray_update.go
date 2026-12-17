package main

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"
)

const (
	firstUpdateCheck = 30 * time.Second
	updateEvery      = 6 * time.Hour
)

// addUpdateItem adds the menu row that offers an update. It stays hidden
// until an update is ready.
func (t *tray) addUpdateItem() {
	t.updateItem = systray.AddMenuItem("", "")
	if _, icon := icons(); icon != nil {
		t.updateItem.SetTemplateIcon(icon, icon)
	}
	t.updateItem.Hide()
	go func() {
		for range t.updateItem.ClickedCh {
			t.restartToUpdate()
		}
	}()
}

// updateMenu adds the update rows to the Settings menu.
func (t *tray) updateMenu(parent *systray.MenuItem) {
	if t.updater == nil {
		return
	}
	parent.AddSeparator()
	t.toggle(parent, "Update automatically", t.settingsNow().AutoUpdate, true, func(s *Settings, on bool) { s.AutoUpdate = on })
	check := parent.AddSubMenuItem("Check for updates (honk "+version+")", "")
	go func() {
		for range check.ClickedCh {
			check.SetTitle("Checking for updates…")
			check.Disable()
			next, err := t.checkUpdate()
			switch {
			case err != nil:
				check.SetTitle("Cannot check for updates. Try again")
			case next == "":
				check.SetTitle("honk " + version + " is the latest")
			default:
				check.SetTitle("Check for updates (honk " + version + ")")
			}
			check.Enable()
		}
	}()
}

// updateLoop checks for an update soon after start, then every few hours,
// while Update automatically is on.
func (t *tray) updateLoop() {
	if t.updater == nil {
		return
	}
	wait := firstUpdateCheck
	for {
		time.Sleep(wait)
		wait = updateEvery
		if t.settingsNow().AutoUpdate {
			t.checkUpdate()
		}
	}
}

func (t *tray) checkUpdate() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	next, err := t.updater.Check(ctx)
	if err != nil {
		slog.Warn("check for update", "err", err)
	}
	t.renderUpdate()
	return next, err
}

// setGoose sets the menubar to the goose and then text, such as " 2" or
// "⚠️". When an update waits, the goose is an image with a badge. Without
// the image, as on Linux, an arrow follows the goose.
func (t *tray) setGoose(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gooseText = text
	icon, _ := icons()
	switch {
	case t.badged && icon != nil:
		systray.SetIcon(icon)
		t.iconShown = true
		systray.SetTitle(text)
		return
	case t.iconShown:
		// Bytes that are not an image clear the icon: systray has no call to remove it.
		systray.SetIcon([]byte{0})
		t.iconShown = false
	}
	if t.badged {
		text += " ⬆"
	}
	systray.SetTitle("🪿" + text)
}

var icons = sync.OnceValues(badgeIcons)

func (t *tray) renderUpdate() {
	waits := t.updater.Ready() != "" || t.updater.Pending() != ""
	t.mu.Lock()
	changed, text := t.badged != waits, t.gooseText
	t.badged = waits
	t.mu.Unlock()
	if changed {
		t.setGoose(text)
	}
	if v := t.updater.Ready(); v != "" {
		t.updateItem.SetTitle("Restart to update to honk " + strings.TrimPrefix(v, "v"))
		t.updateItem.SetTooltip("honk restarts in a second, with your settings")
		t.updateItem.Show()
		return
	}
	if v := t.updater.Pending(); v != "" {
		t.updateItem.SetTitle("Download honk " + strings.TrimPrefix(v, "v") + "…")
		t.updateItem.SetTooltip("honk cannot replace its app in this folder")
		t.updateItem.Show()
		return
	}
	t.updateItem.Hide()
}

func (t *tray) restartToUpdate() {
	if t.updater.Ready() == "" {
		if t.updater.Pending() != "" {
			openBrowser(releasePage)
		}
		return
	}
	if ok, err := t.updater.Install(); !ok {
		slog.Warn("install update", "err", err)
		t.renderUpdate()
		return
	}
	if err := t.updater.Relaunch(); err != nil {
		slog.Warn("relaunch", "err", err)
	}
	systray.Quit()
}

// onExit installs a ready update when you quit, so the next start runs it.
// quitPushWait bounds how long Quit waits for pushes in flight.
const quitPushWait = 3 * time.Second

func (t *tray) onExit() {
	if !t.push.WaitFor(quitPushWait) {
		slog.Warn("quit with pushes still in flight")
	}
	if t.link != nil {
		t.link.Close()
	}
	if t.updater != nil {
		if ok, err := t.updater.Install(); err != nil {
			slog.Warn("install update on quit", "err", err)
		} else if ok {
			slog.Info("installed the update on quit")
		}
	}
	slog.Info("quit")
}
