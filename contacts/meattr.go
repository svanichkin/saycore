package contacts

import "errors"

// Our own card in a folder is the one whose file is marked "me": an
// extended attribute any program can read and set (user.me on Linux,
// which takes only user.* from users; an alternate data stream on
// Windows), its value the card's UID (a file may hold several cards; none:
// the file's first). Plan 9 and file systems without attributes take no
// mark: there a folder has no card of ours.
const meAttr = "me"

// The addresses calls with which are in ghost mode are kept on their card's
// file too, as the attribute "ghost": one a line (a file may hold several
// cards). Where a file takes no attributes, the app keeps them itself.
const ghostAttr = "ghost"

// errNoAttr: no extended attributes here.
var errNoAttr = errors.New("no extended attributes")

// keepAttrs puts from's marks on to, a file written to take its place.
func keepAttrs(from, to string) {
	for _, name := range []string{meAttr, ghostAttr} {
		if v, ok := getAttr(from, name); ok {
			_ = setAttr(to, name, v)
		}
	}
}

// getMe reads a file's mark: the UID of our card in it.
func getMe(path string) (string, bool) { return getAttr(path, meAttr) }
func setMe(path, uid string) error     { return setAttr(path, meAttr, uid) }
func clearMe(path string) error        { return clearAttr(path, meAttr) }
