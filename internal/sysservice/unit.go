package sysservice

import (
	"errors"
	"strings"
	"unicode"
)

// unitMarker begins the unit files that install writes, which are the ones that
// uninstall removes.
const unitMarker = `# Installed by "fractal service install", and removed by "fractal service uninstall".`

// unit is what the systemd unit file of a service says.
type unit struct {
	role    Role
	user    string
	groups  []string // further ones, for graphics cards
	program string
	args    []string
}

func (u unit) file() (string, error) {
	line := []string{u.program}
	line = append(line, u.args...)
	for i, arg := range line {
		if strings.ContainsFunc(arg, unicode.IsControl) {
			return "", errors.New("a flag holds a line break or another control character")
		}
		// systemd expands % everywhere, and $ in arguments.
		escapes := []string{`\`, `\\`, `"`, `\"`, "%", "%%"}
		if i > 0 {
			escapes = append(escapes, "$", "$$")
		}
		line[i] = `"` + strings.NewReplacer(escapes...).Replace(arg) + `"`
	}
	groups := ""
	if len(u.groups) > 0 {
		groups = "SupplementaryGroups=" + strings.Join(u.groups, " ") + "\n"
	}
	// KillMode=mixed, as the program stops the ffmpegs it runs itself: a
	// signal of their own would fail the tasks it means to hand back. It may
	// write to its own program, to update itself, and to wherever the web app
	// is later told to keep copies.
	return unitMarker + `

[Unit]
Description=` + u.role.DisplayName + `
After=network-online.target
Wants=network-online.target

[Service]
User=` + u.user + `
` + groups + `ExecStart=` + strings.Join(line, " ") + `
Restart=on-failure
RestartSec=5
TimeoutStopSec=60
KillMode=mixed
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=full

[Install]
WantedBy=multi-user.target
`, nil
}
