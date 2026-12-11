//go:build windows

package main

import "os/exec"

func openFolder(dir string) error {
	// explorer.exe returns exit code 1 even on success, so only Start it.
	return exec.Command("explorer.exe", dir).Start()
}
