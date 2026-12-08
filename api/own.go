package api

import (
	"strconv"

	"github.com/svanichkin/saycore/core/menu"
)

// Own is an item of the app's own in the settings (SetSettings): its words
// and what it does are the app's; it is shown, chosen and done as every
// item of the menu. Open: it opens a column of them (< and x are put under
// them); Do: it is done; Slide: a slider; Me: our own picture, shown as a
// person's is on their card (our card's, else our initials; no card: an
// empty one), to be seen only.
type Own struct {
	Key   string
	Text  string
	Tick  bool // the one chosen among its column's
	Start bool // chosen as its column opens
	Apart bool // a block of its own begins with it
	Do    func()
	Open  func() []Own
	Slide *Slide
	Me    bool
}

// Slide is a number from 0 to Max moved on a slider, Step at a time; Set is
// told each as it moves. The item's Text is its name.
type Slide struct {
	Value, Max, Step int
	Suffix           string // after the number ("%")
	Set              func(v int)
}

// SetSettings puts the app's own items in the settings: items gives them as
// they are each time the settings are shown. An app not in Go has none.
func SetSettings(items func() []Own) {
	menuMu.Lock()
	defer menuMu.Unlock()
	menuHooks.Settings = nil
	if items != nil {
		menuHooks.Settings = func() []menu.Item { return ownItems(items()) }
	}
	if menuApp != nil {
		menuApp.SetHooks(menuHooks)
	}
}

func ownItems(own []Own) []menu.Item {
	var out []menu.Item
	for _, o := range own {
		if o.Me {
			if a, err := app(); err == nil {
				out = append(out, menu.Item{Key: o.Key, Avatar: a.MyPicture(), Picture: true})
			}
			continue
		}
		it := menu.Item{Key: o.Key, Text: o.Text, Tick: o.Tick, Start: o.Start, Apart: o.Apart}
		if o.Do != nil {
			it.Do = func() { o.Do(); menu.Refresh() }
		}
		if o.Open != nil {
			it.Open = func() []menu.Item { return append(ownItems(o.Open()), menu.BackItem(), menu.CloseItem()) }
		}
		if s := o.Slide; s != nil {
			it.Text = ""
			it.Field = &menu.Field{Placeholder: o.Text, Value: strconv.Itoa(s.Value), Suffix: s.Suffix, Max: s.Max, Step: s.Step, Live: true, Set: func(v string) {
				n, err := strconv.Atoi(v)
				if err != nil || s.Set == nil {
					return
				}
				s.Set(min(max(0, n), s.Max))
				menu.Refresh()
			}}
		}
		out = append(out, it)
	}
	return out
}
