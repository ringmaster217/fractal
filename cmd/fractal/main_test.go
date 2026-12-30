package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		args           []string
		code           int
		stdout, stderr string // substrings; empty means nothing written
	}{
		{nil, exitUsage, "", "Usage:"},
		{[]string{"bogus"}, exitUsage, "", "Usage:"},
		{[]string{"help"}, exitOK, "Usage:", ""},
		{[]string{"-h"}, exitOK, "Usage:", ""},
		{[]string{"--help"}, exitOK, "Usage:", ""},
		{[]string{"version"}, exitOK, "fractal dev\n", ""},
		{[]string{"worker"}, exitUsage, "", "--server or FRACTAL_SERVER is required"},
		{[]string{"service"}, exitUsage, "", "Usage:"},
		{[]string{"service", "-h"}, exitOK, "Usage:", ""},
		{[]string{"service", "bogus", "serve"}, exitUsage, "", "Usage:"},
		{[]string{"service", "start", "bogus"}, exitUsage, "", "Usage:"},
		{[]string{"service", "stop", "serve", "--now"}, exitUsage, "", "Usage:"},
		{[]string{"serve", "-h"}, exitOK, "-data-dir", ""},
		{[]string{"serve", "--log-format", "xml"}, exitUsage, "", "log-format"},
		{[]string{"serve", "--data-dir", "/dev/null/x"}, exitError, "", "server failed"},
	}
	noEnv := func(string) (string, bool) { return "", false }
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			if code := run(t.Context(), tt.args, noEnv, &stdout, &stderr); code != tt.code {
				t.Errorf("exit code = %d, want %d", code, tt.code)
			}
			for _, out := range []struct{ name, got, want string }{
				{"stdout", stdout.String(), tt.stdout},
				{"stderr", stderr.String(), tt.stderr},
			} {
				if (out.want == "") != (out.got == "") || !strings.Contains(out.got, out.want) {
					t.Errorf("%s = %q, want %q", out.name, out.got, out.want)
				}
			}
		})
	}
}
