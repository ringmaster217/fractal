package api

import (
	"errors"
	"net/http"

	"google.golang.org/genproto/googleapis/rpc/code"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/update"
)

// registerSoftwareUpdate registers GetSoftwareUpdate (#211),
// CheckForSoftwareUpdate (#212) and InstallSoftwareUpdate (#213).
func registerSoftwareUpdate(rt *Router, opts Options) {
	updater := opts.Updates
	manage := Require(opts.Auth, fractalv1.Permission_SERVER_MANAGE)

	rt.Handle("GET", "/v1/softwareUpdate", manage(Unary(NoBody,
		func(_ *http.Request, _ *emptypb.Empty) (*fractalv1.SoftwareUpdate, error) {
			return softwareUpdate(updater.Status()), nil
		})))

	rt.Handle("POST", "/v1/softwareUpdate:check", manage(Unary(WholeBody,
		func(r *http.Request, _ *fractalv1.CheckForSoftwareUpdateRequest) (*fractalv1.SoftwareUpdate, error) {
			return softwareUpdate(updater.Check(r.Context())), nil
		})))

	rt.Handle("POST", "/v1/softwareUpdate:install", manage(Unary(WholeBody,
		func(_ *http.Request, _ *fractalv1.InstallSoftwareUpdateRequest) (*fractalv1.SoftwareUpdate, error) {
			status, err := updater.Install()
			switch {
			case errors.Is(err, update.ErrBlocked), errors.Is(err, update.ErrNoUpdate):
				return nil, apierr.FailedPrecondition(err.Error())
			case err != nil:
				return nil, apierr.Internal(err)
			}
			return softwareUpdate(status), nil
		})))
}

var (
	updateStates = map[update.State]fractalv1.SoftwareUpdate_State{
		update.StateUpToDate:       fractalv1.SoftwareUpdate_UP_TO_DATE,
		update.StateAvailable:      fractalv1.SoftwareUpdate_AVAILABLE,
		update.StateDownloading:    fractalv1.SoftwareUpdate_DOWNLOADING,
		update.StateWaitingForIdle: fractalv1.SoftwareUpdate_WAITING_FOR_IDLE,
		update.StateRestarting:     fractalv1.SoftwareUpdate_RESTARTING,
	}
	updateBlockers = map[update.Blocker]fractalv1.SoftwareUpdate_Blocker{
		update.BlockerNotRelease:  fractalv1.SoftwareUpdate_NOT_A_RELEASE,
		update.BlockerContainer:   fractalv1.SoftwareUpdate_CONTAINER,
		update.BlockerNoKey:       fractalv1.SoftwareUpdate_NO_SIGNING_KEY,
		update.BlockerNotWritable: fractalv1.SoftwareUpdate_NOT_WRITABLE,
	}
)

func softwareUpdate(s update.Status) *fractalv1.SoftwareUpdate {
	out := &fractalv1.SoftwareUpdate{
		CurrentVersion: s.Current,
		LatestVersion:  s.Latest,
		ReleaseUrl:     s.ReleaseURL,
		State:          updateStates[s.State],
		Blocker:        updateBlockers[s.Blocker],
	}
	if !s.Checked.IsZero() {
		out.LastCheckTime = timestamppb.New(s.Checked)
	}
	if s.Err != nil {
		// What failed is a download from a public address or a file beside the
		// program: nothing an administrator may not see.
		out.Error = &statuspb.Status{Code: int32(code.Code_UNAVAILABLE), Message: s.Err.Error()}
	}
	return out
}
