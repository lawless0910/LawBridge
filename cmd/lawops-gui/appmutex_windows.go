//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

// appMutexNames must match AppMutex in installer/LawOps.iss: Setup and
// Uninstall look for these mutexes and ask the user to close LawOps
// first. The Global\ one is visible from other sessions, for installs for
// all users.
var appMutexNames = []string{"LawOps.App", `Global\LawOps.App`}

// oldAppMutexNames are the mutexes of the app before it was renamed
// LawOps. AppMutex lists them too, so upgrading over it waits for a
// running LawBridge to close.
var oldAppMutexNames = []string{"LawBridge.App", `Global\LawBridge.App`}

var procCreateMutexW = syscall.NewLazyDLL("kernel32.dll").NewProc("CreateMutexW")

// holdAppMutex creates the mutexes; they live until the process exits.
// Failure only means the installer cannot tell that LawOps is running,
// so errors are ignored.
func holdAppMutex() {
	for _, name := range appMutexNames {
		p, err := syscall.UTF16PtrFromString(name)
		if err != nil {
			continue
		}
		procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(p)))
	}
}
