//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

// appMutexNames must match AppMutex in installer/LawBridge.iss: Setup and
// Uninstall look for these mutexes and ask the user to close LawBridge
// first. The Global\ one is visible from other sessions, for installs for
// all users.
var appMutexNames = []string{"LawBridge.App", `Global\LawBridge.App`}

var procCreateMutexW = syscall.NewLazyDLL("kernel32.dll").NewProc("CreateMutexW")

// holdAppMutex creates the mutexes; they live until the process exits.
// Failure only means the installer cannot tell that LawBridge is running,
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
