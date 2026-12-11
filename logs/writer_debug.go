//go:build debug

package logs

import "io"

// Writer is w as it is: a debug build writes every line.
func Writer(w io.Writer) io.Writer { return w }
