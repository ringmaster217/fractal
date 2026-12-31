//go:build !windows

package main

// runAsService is for Windows, where a service has to speak to the system.
// systemd starts the program like any other.
func runAsService() (int, bool) { return 0, false }
