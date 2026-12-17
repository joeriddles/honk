package main

import (
	"fmt"
	"log/slog"

	"fyne.io/systray"
)

// phoneSlots is the size of the fixed pool of rows in the Paired Phones
// menu. It equals maxDevices, so every paired phone has a row.
const phoneSlots = maxDevices

type phoneSlot struct {
	item *systray.MenuItem
	id   string
}

// phonesMenu adds Pair a Phone… and the Paired Phones submenu to parent.
// Like the Skip orgs menu, it keeps a fixed pool of rows, since a menu row
// cannot go away. Each row has an Unpair item below it.
func (t *tray) phonesMenu(parent *systray.MenuItem) {
	pair := parent.AddSubMenuItem("Pair a Phone…", "Show a code that pairs your phone")
	go func() {
		for range pair.ClickedCh {
			t.openUI("pair")
		}
	}()

	t.phonesSub = parent.AddSubMenuItem("Paired Phones", "")
	for i := range t.phones {
		s := &phoneSlot{item: t.phonesSub.AddSubMenuItem("", "")}
		unpair := s.item.AddSubMenuItem("Unpair", "")
		s.item.Hide()
		t.phones[i] = s
		go func() {
			for range unpair.ClickedCh {
				t.mu.Lock()
				id := s.id
				t.mu.Unlock()
				if id == "" {
					continue
				}
				if err := t.pair.Unpair(id); err != nil {
					slog.Warn("unpair", "err", err)
				}
			}
		}()
	}
	t.renderPhones()
}

// renderPhones fills the Paired Phones rows from devices.json.
func (t *tray) renderPhones() {
	devs, err := t.pair.store.List()
	if err != nil {
		slog.Warn("list devices for the menu", "err", err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(devs) == 0 {
		t.phonesSub.SetTitle("Paired Phones: None")
	} else {
		t.phonesSub.SetTitle(fmt.Sprintf("Paired Phones: %d", len(devs)))
	}
	for i, s := range t.phones {
		if i >= len(devs) {
			s.id = ""
			s.item.Hide()
			continue
		}
		d := devs[i]
		s.id = d.ID
		s.item.SetTitle(phoneTitle(d))
		s.item.Show()
	}
}

func phoneTitle(d Device) string {
	title := fmt.Sprintf("%s · %s", clip(d.Name, 30), d.PairedAt.Format("Jan 2"))
	if d.NeedsRepair {
		title += " · needs re-pair"
	}
	return title
}
