// Package dbg says whether this is a debug build: go build -tags debug
// (make debug). A debug build logs more of a call ([debug] lines, with -log
// debug) and on Windows logs at debug level without flags. A release build
// (go build, make build, the releases) does not.
package dbg
