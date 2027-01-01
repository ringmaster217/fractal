package transcode

// What the workers, present and remembered, can do (spec section 7.5).

import (
	"cmp"
	"context"
	"database/sql"
	"slices"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// report is one account of capabilities: a worker's, or a pool's memory of its
// last.
type report struct {
	caps           *fractalv1.WorkerCapabilities
	online         bool
	workerID, pool string
	seen           time.Time
}

type capabilityKey struct {
	backend fractalv1.HardwareAccelerationSettings_Backend
	name    string
}

// named collects encoders or models by name.
type named map[string]*fractalv1.TranscodeCapabilities_Capability

func (n named) add(names []string, s report) {
	for _, name := range names {
		c := n[name]
		if c == nil {
			c = &fractalv1.TranscodeCapabilities_Capability{Name: name, Availability: fractalv1.TranscodeCapabilities_STALE}
			n[name] = c
		}
		switch {
		case s.online:
			c.Availability, c.LastSeenTime = fractalv1.TranscodeCapabilities_ONLINE, nil
		case c.Availability == fractalv1.TranscodeCapabilities_STALE && !s.seen.IsZero():
			if c.LastSeenTime == nil || s.seen.After(c.LastSeenTime.AsTime()) {
				c.LastSeenTime = timestamppb.New(s.seen)
			}
		}
	}
}

func (n named) list() []*fractalv1.TranscodeCapabilities_Capability {
	out := make([]*fractalv1.TranscodeCapabilities_Capability, 0, len(n))
	for _, c := range n {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b *fractalv1.TranscodeCapabilities_Capability) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

func union(into []string, more []string) []string {
	for _, s := range more {
		if !slices.Contains(into, s) {
			into = append(into, s)
		}
	}
	slices.Sort(into)
	return into
}

// Capabilities returns what can be done. With onlineOnly, what is connected now.
func (w *Workers) Capabilities(ctx context.Context, onlineOnly bool) (*fractalv1.TranscodeCapabilities, error) {
	var (
		sources []report
		out     = &fractalv1.TranscodeCapabilities{}
	)
	err := w.db.Read(ctx, func(tx *sql.Tx) error {
		workers, err := column[string](ctx, tx, "SELECT id FROM workers ORDER BY id")
		if err != nil {
			return err
		}
		for _, id := range workers {
			worker, err := w.readWorker(ctx, tx, id)
			if err != nil {
				return err
			}
			online := false
			switch worker.State {
			case fractalv1.Worker_IDLE, fractalv1.Worker_BUSY, fractalv1.Worker_DRAINING:
				online = true
				out.OnlineWorkerCount++
			default:
				out.OfflineWorkerCount++
			}
			if worker.Enabled {
				out.TotalTaskCapacity += worker.MaxConcurrentTasks
				if online && worker.State != fractalv1.Worker_DRAINING {
					out.OnlineTaskCapacity += worker.MaxConcurrentTasks
				}
			}
			s := report{caps: worker.Capabilities, online: online && worker.Enabled, workerID: id}
			if worker.LastHeartbeatTime != nil {
				s.seen = worker.LastHeartbeatTime.AsTime()
			}
			sources = append(sources, s)
		}
		rows, err := tx.QueryContext(ctx, "SELECT id, capabilities, coalesce(last_seen_time, 0) FROM worker_pools ORDER BY id")
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var (
				id, stored string
				seen       int64
				caps       fractalv1.WorkerCapabilities
			)
			if err := rows.Scan(&id, &stored, &seen); err != nil {
				return err
			}
			if err := protoParse(stored, &caps); err != nil {
				return err
			}
			s := report{caps: &caps, pool: id}
			if seen > 0 {
				s.seen = time.UnixMicro(seen).UTC()
			}
			sources = append(sources, s)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, internalUnlessAPI(err)
	}
	var (
		video, audio, models = named{}, named{}, named{}
		fetched              = named{}
		accelerators         = map[capabilityKey]*fractalv1.TranscodeCapabilities_Accelerator{}
	)
	for _, s := range sources {
		if onlineOnly && !s.online {
			continue
		}
		caps := s.caps
		video.add(caps.GetVideoEncoders(), s)
		audio.add(caps.GetAudioEncoders(), s)
		models.add(caps.GetWhisperModels(), s)
		fetched.add(caps.GetDownloadableWhisperModels(), s)
		out.SupportsTrickplay = out.SupportsTrickplay || caps.GetSupportsTrickplay()
		out.SupportsMarkerDetection = out.SupportsMarkerDetection || caps.GetSupportsMarkerDetection()
		for _, a := range caps.GetAccelerators() {
			key := capabilityKey{a.Backend, a.Name}
			got := accelerators[key]
			if got == nil {
				got = &fractalv1.TranscodeCapabilities_Accelerator{
					Backend: a.Backend, Name: a.Name, Availability: fractalv1.TranscodeCapabilities_STALE,
				}
				accelerators[key] = got
			}
			got.EncodeCodecs, got.DecodeCodecs = union(got.EncodeCodecs, a.EncodeCodecs), union(got.DecodeCodecs, a.DecodeCodecs)
			got.MaxSessions = max(got.MaxSessions, a.MaxSessions)
			switch {
			case s.pool != "":
				got.SourcePoolIds = union(got.SourcePoolIds, []string{s.pool})
			case s.online:
				got.OnlineWorkerIds = union(got.OnlineWorkerIds, []string{s.workerID})
			default:
				got.OfflineWorkerIds = union(got.OfflineWorkerIds, []string{s.workerID})
			}
			switch {
			case s.online:
				got.Availability, got.LastSeenTime = fractalv1.TranscodeCapabilities_ONLINE, nil
			case got.Availability == fractalv1.TranscodeCapabilities_STALE && !s.seen.IsZero():
				if got.LastSeenTime == nil || s.seen.After(got.LastSeenTime.AsTime()) {
					got.LastSeenTime = timestamppb.New(s.seen)
				}
			}
		}
	}
	for _, a := range accelerators {
		out.Accelerators = append(out.Accelerators, a)
	}
	slices.SortFunc(out.Accelerators, func(a, b *fractalv1.TranscodeCapabilities_Accelerator) int {
		return cmp.Or(cmp.Compare(a.Backend, b.Backend), cmp.Compare(a.Name, b.Name))
	})
	out.VideoEncoders, out.AudioEncoders, out.WhisperModels = video.list(), audio.list(), models.list()
	out.DownloadableWhisperModels = fetched.list()
	return out, nil
}
