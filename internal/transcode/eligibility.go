package transcode

// Which worker may be given which task, and why a task waits (spec section
// 9.6.1).

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// The reasons a queued task is not running.
const (
	reasonNoWorker = "NO_MATCHING_WORKER"
	reasonBusy     = "WORKERS_BUSY"
	reasonNoModel  = "MODEL_UNAVAILABLE"
	reasonStorage  = "STORAGE_UNAVAILABLE"
	reasonQueued   = "WAITING_IN_QUEUE"
)

// need is what a task asks of a worker and of the server.
type need struct {
	typ      fractalv1.TranscodeTask_Type
	spec     *fractalv1.TranscodeTask // the profile and transcription snapshots
	dynamic  fractalv1.VideoStream_DynamicRange
	location string
	// spec carries the server's hardware setting as it is now.
	serverHardware bool
}

// agent is a worker as scheduling sees it.
type agent struct {
	caps        *fractalv1.WorkerCapabilities
	labels      map[string]string
	free        int  // tasks it may still take
	schedulable bool // enabled, connected and not draining
}

// The ffmpeg encoders of each codec, software first.
var (
	softwareVideo = map[fractalv1.VideoEncodeSpec_Codec][]string{
		fractalv1.VideoEncodeSpec_H264: {"libx264"},
		fractalv1.VideoEncodeSpec_HEVC: {"libx265"},
		fractalv1.VideoEncodeSpec_AV1:  {"libsvtav1", "libaom-av1", "librav1e"},
	}
	codecName = map[fractalv1.VideoEncodeSpec_Codec]string{
		fractalv1.VideoEncodeSpec_H264: "h264",
		fractalv1.VideoEncodeSpec_HEVC: "hevc",
		fractalv1.VideoEncodeSpec_AV1:  "av1",
	}
	hardwareSuffixes = []string{"_nvenc", "_vaapi", "_qsv", "_videotoolbox", "_amf", "_v4l2m2m", "_rkmpp"}
	audioEncoders    = map[fractalv1.AudioEncodeSpec_Codec][]string{
		fractalv1.AudioEncodeSpec_AAC:  {"aac", "libfdk_aac", "aac_at"},
		fractalv1.AudioEncodeSpec_OPUS: {"libopus", "opus"},
	}
	whisperNames = map[fractalv1.TranscriptionSettings_WhisperModel]string{
		fractalv1.TranscriptionSettings_TINY:            "tiny",
		fractalv1.TranscriptionSettings_TINY_EN:         "tiny.en",
		fractalv1.TranscriptionSettings_BASE:            "base",
		fractalv1.TranscriptionSettings_BASE_EN:         "base.en",
		fractalv1.TranscriptionSettings_SMALL:           "small",
		fractalv1.TranscriptionSettings_SMALL_EN:        "small.en",
		fractalv1.TranscriptionSettings_MEDIUM:          "medium",
		fractalv1.TranscriptionSettings_MEDIUM_EN:       "medium.en",
		fractalv1.TranscriptionSettings_LARGE_V2:        "large-v2",
		fractalv1.TranscriptionSettings_LARGE_V3:        "large-v3",
		fractalv1.TranscriptionSettings_LARGE_V3_TURBO:  "large-v3-turbo",
		fractalv1.TranscriptionSettings_DISTIL_LARGE_V3: "distil-large-v3",
	}
)

// ModelName is the name a worker advertises for the model of a task: what its
// file ggml-{name}.bin is named for.
func ModelName(s *fractalv1.TranscriptionSpec) string {
	if s.GetModel() == fractalv1.TranscriptionSettings_CUSTOM {
		return strings.TrimSuffix(strings.TrimPrefix(s.GetCustomModelId(), "ggml-"), ".bin")
	}
	return whisperNames[s.GetModel()]
}

func hdr(d fractalv1.VideoStream_DynamicRange) bool {
	return d != fractalv1.VideoStream_DYNAMIC_RANGE_UNSPECIFIED && d != fractalv1.VideoStream_SDR
}

// accelerated reports whether the worker has a device that may be used and, if
// encoding in hardware, that encodes the codec.
func accelerated(c *fractalv1.WorkerCapabilities, hw *fractalv1.HardwareAccelerationSettings, codec string) bool {
	return slices.ContainsFunc(c.GetAccelerators(), func(a *fractalv1.Accelerator) bool {
		allowed := len(hw.GetAllowedBackends()) == 0 || slices.Contains(hw.GetAllowedBackends(), a.Backend)
		return allowed && (!hw.GetHardwareEncode() || slices.Contains(a.EncodeCodecs, codec))
	})
}

// canEncodeVideo reports whether a worker can make a video rendition.
func canEncodeVideo(c *fractalv1.WorkerCapabilities, p *fractalv1.ProfileSpec, dynamic fractalv1.VideoStream_DynamicRange) bool {
	codec := p.GetVideo().GetCodec()
	hw := p.GetHardwareAcceleration()
	mode := hw.GetMode()
	if list := hw.GetHardwareCodecs(); len(list) > 0 && !slices.Contains(list, codec) {
		mode = fractalv1.HardwareAccelerationSettings_DISABLED
	}
	software := mode != fractalv1.HardwareAccelerationSettings_REQUIRED &&
		(mode != fractalv1.HardwareAccelerationSettings_PREFERRED || hw.GetAllowSoftwareFallback())
	hardware := (mode == fractalv1.HardwareAccelerationSettings_REQUIRED || mode == fractalv1.HardwareAccelerationSettings_PREFERRED) &&
		accelerated(c, hw, codecName[codec])
	preserve := p.GetDynamicRangeHandling() == fractalv1.TranscodeProfile_PRESERVE && hdr(dynamic)
	wanted := p.GetVideo().GetEncoder()
	return slices.ContainsFunc(c.GetVideoEncoders(), func(e string) bool {
		if wanted != "" && e != wanted {
			return false
		}
		if slices.Contains(softwareVideo[codec], e) {
			// A required accelerator may still only decode.
			decodeOnly := hardware && !hw.GetHardwareEncode()
			if !software && !decodeOnly {
				return false
			}
			// Only libx265 and SVT-AV1 carry Dolby Vision.
			return !preserve || dynamic != fractalv1.VideoStream_DOLBY_VISION || e == "libx265" || e == "libsvtav1"
		}
		isHardware := slices.ContainsFunc(hardwareSuffixes, func(s string) bool { return e == codecName[codec]+s })
		if !isHardware || !hardware || !hw.GetHardwareEncode() {
			return false
		}
		// Hardware H.264 has no 10 bits, and none of it keeps Dolby Vision.
		return !preserve || (codec != fractalv1.VideoEncodeSpec_H264 && dynamic != fractalv1.VideoStream_DOLBY_VISION)
	})
}

// capable reports whether the worker could run the task, were it free.
func capable(a *agent, n *need) bool {
	c := a.caps
	switch n.typ {
	case fractalv1.TranscodeTask_RENDITION:
		p := n.spec.GetProfileSpec()
		for k, v := range p.GetWorkerSelector() {
			if got, ok := a.labels[k]; !ok || got != v {
				return false
			}
		}
		return c.GetSupportsRendition() && canEncodeVideo(c, p, n.dynamic)
	case fractalv1.TranscodeTask_AUDIO_RENDITION:
		audio := n.spec.GetProfileSpec().GetAudio()
		return c.GetSupportsAudioRendition() && slices.ContainsFunc(c.GetAudioEncoders(), func(e string) bool {
			if want := audio.GetEncoder(); want != "" {
				return e == want
			}
			return slices.Contains(audioEncoders[audio.GetCodec()], e)
		})
	case fractalv1.TranscodeTask_TRANSCRIPTION:
		model := ModelName(n.spec.GetTranscriptionSpec())
		return c.GetSupportsTranscription() &&
			(slices.Contains(c.GetWhisperModels(), model) || slices.Contains(c.GetDownloadableWhisperModels(), model))
	case fractalv1.TranscodeTask_TRICKPLAY:
		return c.GetSupportsTrickplay()
	case fractalv1.TranscodeTask_MARKER_DETECTION:
		return c.GetSupportsMarkerDetection()
	}
	return false
}

// writes reports whether the output of a task goes to a storage location.
func (n *need) writes() bool { return n.typ != fractalv1.TranscodeTask_MARKER_DETECTION }

// needColumns are read by scanNeed, from taskTables joined to items.
const (
	needColumns = "t.type, t.spec, t.hardware_from_server, i.source, j.storage_location_id"
	needTables  = taskTables + " JOIN items i ON i.id = j.item_id"
)

// followServer gives a task that takes the server's hardware setting the one in
// st.
func followServer(task *fractalv1.TranscodeTask, st *fractalv1.TranscodingSettings) {
	if p := task.GetProfileSpec(); p != nil {
		p.HardwareAcceleration = proto.CloneOf(st.GetHardwareAcceleration())
	}
}

// scanNeed reads the needColumns of a queued task, as it would be leased under
// st, and any more columns after them.
func scanNeed(sc store.Scanner, st *fractalv1.TranscodingSettings, more ...any) (*need, error) {
	var (
		n            = &need{spec: &fractalv1.TranscodeTask{}}
		typ          int32
		spec, source string
	)
	if err := sc.Scan(append([]any{&typ, &spec, &n.serverHardware, &source, &n.location}, more...)...); err != nil {
		return nil, err
	}
	n.typ = fractalv1.TranscodeTask_Type(typ)
	if err := protojson.Unmarshal([]byte(spec), n.spec); err != nil {
		return nil, err
	}
	if n.serverHardware {
		followServer(n.spec, st)
	}
	var media fractalv1.MediaSource
	if err := protoParse(source, &media); err != nil {
		return nil, err
	}
	n.dynamic = media.GetVideo().GetDynamicRange()
	return n, nil
}

// loads is how many tasks are under lease, by worker and by job.
type loads struct {
	total   int
	workers map[string]int
	jobs    map[string]int
}

func readLoads(ctx context.Context, q store.Querier) (loads, error) {
	l := loads{workers: map[string]int{}, jobs: map[string]int{}}
	rows, err := q.QueryContext(ctx, `SELECT assigned_worker_id, job_id FROM transcode_tasks
		WHERE state IN (2, 3) AND lease_id != ''`)
	if err != nil {
		return l, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var worker, job string
		if err := rows.Scan(&worker, &job); err != nil {
			return l, err
		}
		l.total++
		l.workers[worker]++
		l.jobs[job]++
	}
	return l, rows.Err()
}

// capped reports whether the server's own caps keep a job from another lease.
func capped(st *fractalv1.TranscodingSettings, l loads, jobID string) bool {
	if n := int(st.GetMaxConcurrentTasks()); n > 0 && l.total >= n {
		return true
	}
	n := int(st.GetMaxConcurrentJobs())
	return n > 0 && l.jobs[jobID] == 0 && len(l.jobs) >= n
}

// writable is the storage locations that can take output now.
func (j *Jobs) writable(ctx context.Context, q store.Querier) (map[string]bool, error) {
	candidates, err := j.locations.Candidates(ctx, q)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, c := range candidates {
		out[c.ID] = c.Writable
	}
	return out, nil
}

// readAgents returns every worker as scheduling sees it.
func readAgents(ctx context.Context, q store.Querier, l loads) ([]*agent, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, state, capabilities, labels, admin_max_tasks, reported_max_tasks FROM workers`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*agent
	for rows.Next() {
		var (
			id, capabilities, labels string
			state, admin, reported   int32
		)
		if err := rows.Scan(&id, &state, &capabilities, &labels, &admin, &reported); err != nil {
			return nil, err
		}
		a, err := newAgent(capabilities, labels)
		if err != nil {
			return nil, err
		}
		s := fractalv1.Worker_State(state)
		a.schedulable = s == fractalv1.Worker_IDLE || s == fractalv1.Worker_BUSY
		a.free = int(effectiveMax(admin, reported)) - l.workers[id]
		out = append(out, a)
	}
	return out, rows.Err()
}

func newAgent(capabilities, labels string) (*agent, error) {
	a := &agent{caps: &fractalv1.WorkerCapabilities{}}
	if err := protoParse(capabilities, a.caps); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(labels), &a.labels); err != nil {
		return nil, err
	}
	return a, nil
}

// explain says of each queued task why it is not running.
func (j *Jobs) explain(ctx context.Context, q store.Querier, tasks ...*fractalv1.TranscodeTask) error {
	queued := slices.DeleteFunc(slices.Clone(tasks), func(t *fractalv1.TranscodeTask) bool {
		return t.State != fractalv1.TranscodeTask_QUEUED
	})
	if len(queued) == 0 {
		return nil
	}
	l, err := readLoads(ctx, q)
	if err != nil {
		return err
	}
	agents, err := readAgents(ctx, q, l)
	if err != nil {
		return err
	}
	writable, err := j.writable(ctx, q)
	if err != nil {
		return err
	}
	st := j.settings.Current().GetTranscoding()
	for _, t := range queued {
		n, err := scanNeed(q.QueryRowContext(ctx, "SELECT "+needColumns+" FROM "+needTables+" WHERE t.id = ?", t.Id), st)
		if errors.Is(err, sql.ErrNoRows) {
			continue // deleted meanwhile
		}
		if err != nil {
			return err
		}
		t.SchedulingReason = reason(n, agents, writable, capped(st, l, t.JobId))
	}
	return nil
}

func reason(n *need, agents []*agent, writable map[string]bool, capped bool) string {
	if n.writes() && !writable[n.location] {
		return reasonStorage
	}
	var able, free, transcribers bool
	for _, a := range agents {
		if !a.schedulable {
			continue
		}
		transcribers = transcribers || (n.typ == fractalv1.TranscodeTask_TRANSCRIPTION && a.caps.GetSupportsTranscription())
		if capable(a, n) {
			able = true
			free = free || a.free > 0
		}
	}
	switch {
	case !able && transcribers:
		return reasonNoModel
	case !able:
		return reasonNoWorker
	case capped || free:
		return reasonQueued
	}
	return reasonBusy
}
