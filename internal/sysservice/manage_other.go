//go:build !linux && !windows

package sysservice

import (
	"context"
	"errors"
	"io"
)

var errUnsupported = errors.New("services are installed this way on Linux and Windows only")

// Install is not supported on this system.
func Install(context.Context, Role, []string, string, io.Writer) error { return errUnsupported }

// Uninstall is not supported on this system.
func Uninstall(context.Context, Role, io.Writer) error { return errUnsupported }

// Start is not supported on this system.
func Start(context.Context, Role) error { return errUnsupported }

// Stop is not supported on this system.
func Stop(context.Context, Role) error { return errUnsupported }

// Status is not supported on this system.
func Status(context.Context, Role) (string, error) { return "", errUnsupported }
