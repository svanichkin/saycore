package api

// Photo is the picture on the card uid (an Avatar's; its tag: another
// picture, another tag) as the card has it (JPEG, PNG, GIF; nil: none): the
// app cuts and scales it as it likes.
func Photo(uid, tag string) []byte {
	a, err := TheApp()
	if err != nil || tag == "" {
		return nil
	}
	return a.Store().Photo(uid)
}
