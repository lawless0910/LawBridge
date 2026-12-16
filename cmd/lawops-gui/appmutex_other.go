//go:build !windows

package main

// holdAppMutex is only needed by the Windows installer.
func holdAppMutex() {}
