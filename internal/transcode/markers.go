package transcode

// Marker detection (spec section 6.7.1) as jobs and tasks have it: what is
// found is kept by the markers package.

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/catalog"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// MarkerStore takes what marker detection tasks find.
type MarkerStore interface {
	// Detected works out what a completion is to write, before the transaction
	// that completes the task. apply writes it there; done is called after.
	Detected(ctx context.Context, itemID, taskID string, spec *fractalv1.MarkerDetectionSpec, req *fractalv1.CompleteLeaseRequest) (
		apply func(context.Context, *sql.Tx) (*fractalv1.MarkerDetectionSummary, []string, error), done func(), err error)
}

type applyMarkers func(context.Context, *sql.Tx) (*fractalv1.MarkerDetectionSummary, []string, error)

// detected works out the markers of the detection task a lease holds; nil for
// any other lease.
func (w *Workers) detected(ctx context.Context, workerID, leaseID string, req *fractalv1.CompleteLeaseRequest) (
	applyMarkers, func(), error,
) {
	none := func() {}
	if w.jobs.markers == nil {
		return nil, none, nil
	}
	var (
		taskID, itemID, spec string
		kind                 int32
	)
	err := w.db.Reader().QueryRowContext(ctx, `SELECT t.id, t.type, t.spec, j.item_id FROM `+needTables+
		" WHERE t.lease_id = ? AND t.assigned_worker_id = ?", leaseID, workerID).Scan(&taskID, &kind, &spec, &itemID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && fractalv1.TranscodeTask_Type(kind) != fractalv1.TranscodeTask_MARKER_DETECTION {
		return nil, none, nil
	}
	if err != nil {
		return nil, none, apierr.Internal(err)
	}
	task := &fractalv1.TranscodeTask{}
	if err := protoParse(spec, task); err != nil {
		return nil, none, apierr.Internal(err)
	}
	apply, done, err := w.jobs.markers.Detected(ctx, itemID, taskID, task.GetMarkerDetectionSpec(), req)
	if err != nil {
		return nil, none, apierr.From(err)
	}
	return apply, done, nil
}

// DetectMarkers queues a job that only looks for an item's markers.
func (j *Jobs) DetectMarkers(ctx context.Context, v catalog.Viewer, userID string, check func(*sql.Tx) error,
	req *fractalv1.DetectMarkersRequest,
) (*fractalv1.TranscodeJob, error) {
	yes, no := true, false
	r := request{
		itemID: req.ItemId, noProfiles: true, priority: req.Priority, transcription: &no, trickplay: &no, markers: &yes,
	}
	return j.one(ctx, v, userID, "", false, req, check, r)
}
