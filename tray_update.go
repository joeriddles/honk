package main

import (
	"context"
	"log/slog"
	"runtime"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

const (
	firstUpdateCheck = 30 * time.Second
	updateEvery      = 6 * time.Hour
)

// addUpdateItem adds the menu row that offers an update. It stays hidden
// until an update is ready.
func (t *tray) addUpdateItem(menu *application.Menu) {
	t.updateItem = menu.Add("").SetHidden(true).SetBitmap(updateItemIcon).
		OnClick(func(*application.Context) { t.restartToUpdate() })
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

// Keep the count next to the icon. An error takes priority over an update.
func (t *tray) setGoose(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gooseText = text
	icon := trayIcon
	if text == "⚠️" {
		icon = warningIcon
		if runtime.GOOS == "darwin" {
			text = ""
		}
	} else if t.badged {
		icon = updateIcon
		if runtime.GOOS != "darwin" {
			text += " ⬆"
		}
	}
	// macOS tints a template icon to fit the menubar. Linux shows it as is,
	// so Linux gets the color icon.
	if runtime.GOOS == "darwin" {
		t.icon.SetTemplateIcon(icon)
	} else {
		t.icon.SetIcon(colorIcon)
	}
	t.icon.SetLabel(text)
}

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
		t.updateItem.SetLabel("Restart to update to honk " + strings.TrimPrefix(v, "v")).
			SetTooltip("honk restarts in a second, with your settings").
			SetHidden(false)
		return
	}
	if v := t.updater.Pending(); v != "" {
		t.updateItem.SetLabel("Download honk " + strings.TrimPrefix(v, "v") + "…").
			SetTooltip("honk cannot replace its app in this folder").
			SetHidden(false)
		return
	}
	t.updateItem.SetHidden(true)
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
	t.app.Quit()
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
