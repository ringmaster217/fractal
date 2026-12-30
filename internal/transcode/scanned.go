package transcode

import (
	"context"
	"database/sql"

	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// Scanned is a catalog.ScannedFunc: with MarkerSettings.auto_detect_on_scan,
// what a scan added or found changed has its markers detected. A failure to
// queue that is no failure of the scan.
func (j *Jobs) Scanned(ctx context.Context, scan catalog.Scanned) error {
	cfg := j.settings.Current().GetMarkers()
	if !cfg.GetEnabled() || !cfg.GetAutoDetectOnScan() || len(scan.Items) == 0 {
		return nil
	}
	f := &FanOut{
		Request: &fractalv1.DetectSeasonMarkersRequest{}, NoProfiles: true, SkipExisting: true,
		Items: func(*sql.Tx) ([]string, error) { return scan.Items, nil },
	}
	yes, no := true, false
	f.Common.IncludeTranscription, f.Common.IncludeTrickplay, f.Common.IncludeMarkerDetection = &no, &no, &yes
	if _, err := j.TranscodeMany(ctx, catalog.Everything, "", f); err != nil {
		j.log.Warn("queueing marker detection after a scan", "library", scan.LibraryID, "error", err)
	}
	return nil
}
