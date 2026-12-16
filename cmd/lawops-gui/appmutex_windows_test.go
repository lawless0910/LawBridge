//go:build windows

package main

import (
	"os"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func TestHoldAppMutex(t *testing.T) {
	holdAppMutex()
	openMutex := syscall.NewLazyDLL("kernel32.dll").NewProc("OpenMutexW")
	const synchronize = 0x00100000
	for _, name := range appMutexNames {
		p, err := syscall.UTF16PtrFromString(name)
		if err != nil {
			t.Fatal(err)
		}
		h, _, err := openMutex.Call(synchronize, 0, uintptr(unsafe.Pointer(p)))
		if h == 0 {
			t.Errorf("mutex %q does not exist: %v", name, err)
			continue
		}
		syscall.CloseHandle(syscall.Handle(h))
	}
}

func TestAppMutexMatchesInstaller(t *testing.T) {
	iss, err := os.ReadFile("../../installer/LawOps.iss")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^AppMutex=(.*?)\r?$`).FindSubmatch(iss)
	if m == nil {
		t.Fatal("no AppMutex line in LawOps.iss")
	}
	if got, want := string(m[1]), strings.Join(append(appMutexNames, oldAppMutexNames...), ","); got != want {
		t.Errorf("LawOps.iss has AppMutex=%s, the app creates %s", got, want)
	}
}
