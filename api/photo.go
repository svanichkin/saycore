package api

import (
	"bytes"
	"image"
	"image/png"

	"github.com/svanichkin/saycore/core/menu"
)

// PhotoImage is the picture of an item's avatar, w x h pixels (nil: none,
// its initials are shown): for a screen in Go.
func PhotoImage(a *Avatar, w, h int) image.Image {
	if a == nil {
		return nil
	}
	return menu.Photo(&menu.Avatar{UID: a.UID, Tag: a.Tag}, w, h)
}

// Photo is the picture of the card uid (an item's Avatar, its tag), w x h
// pixels as PNG (nil: none).
func Photo(uid, tag string, w, h int) []byte {
	img := PhotoImage(&Avatar{UID: uid, Tag: tag}, w, h)
	if img == nil {
		return nil
	}
	var b bytes.Buffer
	if png.Encode(&b, img) != nil {
		return nil
	}
	return b.Bytes()
}
