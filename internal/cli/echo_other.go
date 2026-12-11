//go:build !windows && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package cli

import "os"

// echoOff is not supported here; what is typed shows.
func echoOff(*os.File) (restore func(), ok bool) { return nil, false }
