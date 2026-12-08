package api

import "github.com/svanichkin/saycore/core/menu"

// Photo is the picture on the card uid (an item's Avatar, its tag: another
// picture, another tag) as the card has it (JPEG, PNG, GIF; nil: none): the
// app cuts and scales it as it likes.
func Photo(uid, tag string) []byte { return menu.Photo(&menu.Avatar{UID: uid, Tag: tag}) }
