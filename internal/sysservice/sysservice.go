// Package sysservice installs and controls the server and the remote worker as
// services: of Windows, or of systemd on Linux. On Windows it also speaks to the
// service control manager for the running program. What does not need one system
// builds everywhere, so that it is tested everywhere.
package sysservice

import "errors"

var errNotInstalled = errors.New("the service is not installed")

// A Role is what a service of this program runs.
type Role struct {
	Command     string // the subcommand: "serve" or "worker"
	Name        string // of the service
	DisplayName string
	Description string
	Folder      string // of its copy of the program, under the Fractal folder
	DirFlag     string // the flag naming the directory it keeps its files in
}

// The roles.
var (
	Server = Role{
		Command: "serve", Name: "fractal", DisplayName: "Fractal Media Server",
		Description: "Serves the Fractal media library.", Folder: "server", DirFlag: "data-dir",
	}
	Worker = Role{
		Command: "worker", Name: "fractal-worker", DisplayName: "Fractal Transcode Worker",
		Description: "Transcodes for a Fractal media server.", Folder: "worker", DirFlag: "work-dir",
	}
)

// RoleFor returns the role of a subcommand.
func RoleFor(command string) (Role, bool) {
	for _, r := range []Role{Server, Worker} {
		if r.Command == command {
			return r, true
		}
	}
	return Role{}, false
}

// Account is who the Windows service runs as: a virtual account of its own,
// which needs no password and may do no more than it is granted. On Linux the
// account is a system user named as the service is.
func (r Role) Account() string { return `NT SERVICE\` + r.Name }
