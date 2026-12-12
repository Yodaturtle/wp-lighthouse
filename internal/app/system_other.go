//go:build !linux

package app

// readPlatform has nothing to read outside of Linux; Lighthouse runs there in its container.
func readPlatform(st *SystemStatus, dataDir string) {}
