package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/update"
)

func (e *authEnv) softwareUpdate(r response) *fractalv1.SoftwareUpdate {
	e.t.Helper()
	e.status(r, 200)
	return decode(e, r, &fractalv1.SoftwareUpdate{})
}

func TestSoftwareUpdate(t *testing.T) {
	releases := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/latest" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/tag/v1.1.0", http.StatusFound)
	}))
	t.Cleanup(releases.Close)
	binary := filepath.Join(t.TempDir(), "fractal")
	if err := os.WriteFile(binary, []byte("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	updater := func(version string, container bool) *update.Updater {
		return update.New(update.Options{
			Version: version, Binary: binary, Releases: &update.Releases{URL: releases.URL},
			// Nothing runs the updater, so nothing is installed.
			Key: make([]byte, 32), Container: container,
		})
	}

	t.Run("available", func(t *testing.T) {
		e := newAuthEnv(t, envOptions{updates: updater("v1.0.0", false)})
		token := e.setup().AccessToken

		got := e.softwareUpdate(e.get("/v1/softwareUpdate", token))
		if got.CurrentVersion != "v1.0.0" || got.LatestVersion != "" || got.State != fractalv1.SoftwareUpdate_STATE_UNSPECIFIED ||
			got.LastCheckTime != nil {
			t.Errorf("before a check: %v", got)
		}
		e.status(e.post("/v1/softwareUpdate:install", token, "{}"), 400)

		got = e.softwareUpdate(e.post("/v1/softwareUpdate:check", token, "{}"))
		if got.LatestVersion != "v1.1.0" || got.State != fractalv1.SoftwareUpdate_AVAILABLE ||
			got.Blocker != fractalv1.SoftwareUpdate_BLOCKER_UNSPECIFIED || got.ReleaseUrl != releases.URL+"/tag/v1.1.0" ||
			got.LastCheckTime == nil || got.Error != nil {
			t.Errorf("after a check: %v", got)
		}
		got = e.softwareUpdate(e.post("/v1/softwareUpdate:install", token, "{}"))
		if got.State != fractalv1.SoftwareUpdate_DOWNLOADING {
			t.Errorf("after install: %v", got)
		}
	})

	t.Run("in a container", func(t *testing.T) {
		e := newAuthEnv(t, envOptions{updates: updater("v1.0.0", true)})
		token := e.setup().AccessToken
		got := e.softwareUpdate(e.post("/v1/softwareUpdate:check", token, "{}"))
		if got.State != fractalv1.SoftwareUpdate_AVAILABLE || got.Blocker != fractalv1.SoftwareUpdate_CONTAINER {
			t.Errorf("after a check: %v", got)
		}
		e.status(e.post("/v1/softwareUpdate:install", token, "{}"), 400)
	})

	t.Run("a development build", func(t *testing.T) {
		e := newAuthEnv(t, envOptions{})
		token := e.setup().AccessToken
		got := e.softwareUpdate(e.post("/v1/softwareUpdate:check", token, "{}"))
		if got.Blocker != fractalv1.SoftwareUpdate_NOT_A_RELEASE || got.LatestVersion != "" {
			t.Errorf("after a check: %v", got)
		}
	})

	t.Run("settings", func(t *testing.T) {
		e := newAuthEnv(t, envOptions{})
		token := e.setup().AccessToken
		u := e.settings(token).Updates
		if !u.InstallAutomatically || u.CheckInterval.AsDuration().Hours() != 6 {
			t.Errorf("defaults: %v", u)
		}
		e.status(e.patchSettings(token, "updates.checkInterval", `{"updates":{"checkInterval":"60s"}}`), 400)
		e.status(e.patchSettings(token, "updates.checkInterval", `{"updates":{"checkInterval":"0s"}}`), 200)
		e.status(e.patchSettings(token, "updates.installAutomatically", `{"updates":{}}`), 200)
		u = e.settings(token).Updates
		if u.InstallAutomatically || u.CheckInterval.AsDuration() != 0 {
			t.Errorf("after the updates: %v", u)
		}
	})
}
