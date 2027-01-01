package transcode

import (
	"cmp"
	"context"
	"database/sql"
	"slices"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// QueueDepths counts the queued tasks by type and by why they wait (spec
// section 7.11).
func (j *Jobs) QueueDepths(ctx context.Context) ([]*fractalv1.QueueDepth, error) {
	type key struct {
		typ    fractalv1.TranscodeTask_Type
		reason string
	}
	counts := map[key]int32{}
	err := j.db.Read(ctx, func(tx *sql.Tx) error {
		l, err := readLoads(ctx, tx)
		if err != nil {
			return err
		}
		agents, err := readAgents(ctx, tx, l)
		if err != nil {
			return err
		}
		writable, err := j.writable(ctx, tx)
		if err != nil {
			return err
		}
		st := j.settings.Current().GetTranscoding()
		rows, err := tx.QueryContext(ctx, "SELECT "+needColumns+", t.job_id FROM "+needTables+" WHERE t.state = ?",
			int32(fractalv1.TranscodeTask_QUEUED))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var job string
			n, err := scanNeed(rows, st, &job)
			if err != nil {
				return err
			}
			counts[key{n.typ, reason(n, agents, writable, capped(st, l, job))}]++
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := make([]*fractalv1.QueueDepth, 0, len(counts))
	for k, n := range counts {
		out = append(out, &fractalv1.QueueDepth{Type: k.typ, SchedulingReason: k.reason, TaskCount: n})
	}
	slices.SortFunc(out, func(a, b *fractalv1.QueueDepth) int {
		return cmp.Or(cmp.Compare(a.Type, b.Type), cmp.Compare(a.SchedulingReason, b.SchedulingReason))
	})
	return out, nil
}

// Counts returns how many workers are connected and how many that are enabled
// are not.
func (w *Workers) Counts(ctx context.Context) (online, offline int, err error) {
	rows, err := w.db.Reader().QueryContext(ctx,
		"SELECT enabled, registered, draining, last_heartbeat_time, register_time FROM workers")
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var s session
		if err := rows.Scan(&s.enabled, &s.registered, &s.draining, &s.heartbeat, &s.registerTime); err != nil {
			return 0, 0, err
		}
		switch w.stateOf(s) {
		case fractalv1.Worker_IDLE, fractalv1.Worker_DRAINING:
			online++
		case fractalv1.Worker_OFFLINE:
			offline++
		}
	}
	return online, offline, rows.Err()
}
