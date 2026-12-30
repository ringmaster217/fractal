//go:build !linux

package worker

import "os/exec"

func isolate(*exec.Cmd) {}
