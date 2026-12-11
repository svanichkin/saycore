//go:build !debug

package logs

import "io"

// Writer is w without the [debug] and [trace] lines: a release build's.
func Writer(w io.Writer) io.Writer { return filter{w} }
