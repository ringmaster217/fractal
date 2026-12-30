package update

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// State is how far an Updater is with the release it knows of.
type State int

// The states.
const (
	StateUnknown State = iota // no check has found a release
	StateUpToDate
	StateAvailable
	StateDownloading
	StateWaitingForIdle
	StateRestarting
)

// Blocker is why a program cannot replace itself.
type Blocker int

// The blockers.
const (
	BlockerNone        Blocker = iota
	BlockerNotRelease          // not built from a release
	BlockerContainer           // the image is what is upgraded
	BlockerNoKey               // nothing to verify a download with
	BlockerNotWritable         // the program's directory
)

func (b Blocker) String() string {
	switch b {
	case BlockerNotRelease:
		return "this build is not a release"
	case BlockerContainer:
		return "it runs in a container; upgrade the image"
	case BlockerNoKey:
		return "this build has no key to verify releases with"
	case BlockerNotWritable:
		return "the directory of the program is not writable"
	default:
		return ""
	}
}

// Status is what an Updater knows.
type Status struct {
	Current    string // the running version
	Latest     string // the release to run, "" if not known
	ReleaseURL string // the page of Latest
	State      State
	Blocker    Blocker
	Checked    time.Time // of the last check that succeeded
	Err        error     // of the last check or installation, if it failed
}

// The errors of Install.
var (
	ErrBlocked  = errors.New("this program cannot update itself")
	ErrNoUpdate = errors.New("there is no update to install")
)

// Options configures an Updater.
type Options struct {
	Version  string    // the running version
	Binary   string    // the running program, from Executable
	Releases *Releases // required
	// Target is the release to run. Nil is the newest one.
	Target func(context.Context) (string, error)
	// Match installs Target whenever it differs from the running version, even
	// when it is older. Otherwise only a newer one is installed.
	Match bool
	// Automatic says whether to install without being asked. Nil is yes.
	Automatic func() bool
	// Interval is how often to check; 0 is never. Call Changed when it or
	// Automatic changes.
	Interval func() time.Duration
	// Idle says whether the program may restart now. Nil is always.
	Idle func(context.Context) (bool, error)
	// Prepare runs just before the program is replaced by version. An error
	// puts the installation off to the next check.
	Prepare func(ctx context.Context, version string) error
	Log     *slog.Logger // nil discards

	// Key verifies releases, and Container says that this build is in an image.
	// Zero values take what was compiled in.
	Key       ed25519.PublicKey
	Container bool
	// IdlePoll is how often Idle is asked again; 0 is every few seconds.
	IdlePoll time.Duration
}

const (
	defaultIdlePoll = 5 * time.Second
	checkTimeout    = time.Minute
	downloadTimeout = 30 * time.Minute
)

// Updater keeps a program at the release it should run. Run does the work;
// the other methods may be called while it does.
type Updater struct {
	opts Options
	log  *slog.Logger
	kick chan struct{}

	checking sync.Mutex // one check at a time

	mu        sync.Mutex // guards what follows
	latest    string
	checked   time.Time
	attempted time.Time // of the last check, whether it succeeded or not
	err       error
	busy      State  // of an installation under way, or StateUnknown
	forced    bool   // asked for: do not wait to be idle
	failed    string // the release that could not be installed, until the next check
	announced string // the release last logged

	// The download that waits to be put in place; only Run and Once use it.
	// The path is empty if another process has replaced the program already.
	staged struct{ version, path string }
}

// New returns an Updater.
func New(opts Options) *Updater {
	if opts.Key == nil {
		key, err := PublicKey()
		if err != nil {
			panic(err) // a mistake in the source, which the tests find
		}
		opts.Key = key
	}
	opts.Container = opts.Container || Container()
	if opts.Target == nil {
		opts.Target = opts.Releases.Latest
	}
	if opts.IdlePoll <= 0 {
		opts.IdlePoll = defaultIdlePoll
	}
	log := opts.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if opts.Binary != "" {
		cleanOld(opts.Binary)
	}
	return &Updater{opts: opts, log: log, kick: make(chan struct{}, 1)}
}

func (u *Updater) blocker() Blocker {
	switch {
	case !IsRelease(u.opts.Version):
		return BlockerNotRelease
	case u.opts.Container:
		return BlockerContainer
	case len(u.opts.Key) == 0:
		return BlockerNoKey
	case u.opts.Binary == "" || writable(u.opts.Binary) != nil:
		return BlockerNotWritable
	default:
		return BlockerNone
	}
}

// differs reports whether the release version should replace the running one.
func (u *Updater) differs(version string) bool {
	if version == "" || !IsRelease(u.opts.Version) {
		return false
	}
	if u.opts.Match {
		return version != u.opts.Version
	}
	return newer(version, u.opts.Version)
}

func (u *Updater) automatic() bool { return u.opts.Automatic == nil || u.opts.Automatic() }

func (u *Updater) interval() time.Duration {
	if u.opts.Interval == nil || !IsRelease(u.opts.Version) {
		return 0
	}
	return u.opts.Interval()
}

// Status is what is known now.
func (u *Updater) Status() Status {
	blocker := u.blocker()
	u.mu.Lock()
	defer u.mu.Unlock()
	s := Status{
		Current: u.opts.Version, Latest: u.latest, Blocker: blocker, Checked: u.checked, Err: u.err, State: u.busy,
	}
	if u.latest != "" {
		s.ReleaseURL = u.opts.Releases.PageURL(u.latest)
	}
	if s.State == StateUnknown && u.latest != "" {
		s.State = StateUpToDate
		if u.differs(u.latest) {
			s.State = StateAvailable
		}
	}
	return s
}

// Changed makes Run look again at Automatic and Interval.
func (u *Updater) Changed() {
	select {
	case u.kick <- struct{}{}:
	default:
	}
}

// Check asks now what release to run, and returns what is then known. A build
// that is not a release does not ask.
func (u *Updater) Check(ctx context.Context) Status {
	u.check(ctx)
	u.Changed()
	return u.Status()
}

func (u *Updater) check(ctx context.Context) {
	if !IsRelease(u.opts.Version) {
		return
	}
	u.checking.Lock()
	defer u.checking.Unlock()
	u.mu.Lock()
	u.attempted = time.Now()
	u.mu.Unlock()

	bounded, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	version, err := u.opts.Target(bounded)
	if ctx.Err() != nil {
		return
	}
	u.mu.Lock()
	if err != nil {
		u.err = err
		u.mu.Unlock()
		u.log.Warn("checking for updates", "error", err)
		return
	}
	// A server that is not a release build gives its workers nothing to run.
	if !IsRelease(version) {
		version = ""
	}
	u.latest, u.checked, u.err, u.failed = version, time.Now(), nil, ""
	announce := u.differs(version) && version != u.announced
	if announce {
		u.announced = version
	}
	u.mu.Unlock()
	if announce {
		if blocker := u.blocker(); blocker != BlockerNone {
			u.log.Warn("another version is available, but is not installed", "version", version, "reason", blocker.String())
		} else {
			u.log.Info("another version is available", "version", version, "installs_by_itself", u.automatic())
		}
	}
}

// Install installs the release that is available without waiting for the
// program to be idle. It returns at once; Run does it.
func (u *Updater) Install() (Status, error) {
	if blocker := u.blocker(); blocker != BlockerNone {
		return u.Status(), fmt.Errorf("%w: %s", ErrBlocked, blocker)
	}
	u.mu.Lock()
	if !u.differs(u.latest) {
		u.mu.Unlock()
		return u.Status(), ErrNoUpdate
	}
	u.forced, u.failed = true, ""
	if u.busy == StateUnknown || u.busy == StateWaitingForIdle {
		u.busy = StateDownloading
	}
	u.mu.Unlock()
	u.Changed()
	return u.Status(), nil
}

// Once checks and, if a release is to be installed, does so. It reports whether
// the new program is in place, so that this one should restart.
func (u *Updater) Once(ctx context.Context) bool {
	u.check(ctx)
	return u.step(ctx)
}

// Run checks every Interval and installs what it finds. It returns true once
// the new program is in place and this one should restart, or false when ctx
// ends.
func (u *Updater) Run(ctx context.Context) bool {
	defer u.discard()
	for {
		if u.due() {
			u.check(ctx)
		}
		if u.step(ctx) {
			return true
		}
		var timer <-chan time.Time
		if wait, ok := u.wait(); ok {
			timer = time.After(wait)
		}
		select {
		case <-ctx.Done():
			return false
		case <-u.kick:
		case <-timer:
		}
	}
}

func (u *Updater) due() bool {
	interval := u.interval()
	u.mu.Lock()
	defer u.mu.Unlock()
	return interval > 0 && time.Since(u.attempted) >= interval
}

// wait is how long there is nothing to do, unless Changed is called.
func (u *Updater) wait() (time.Duration, bool) {
	interval := u.interval()
	u.mu.Lock()
	defer u.mu.Unlock()
	wait, ok := time.Duration(0), false
	if interval > 0 {
		wait, ok = max(interval-time.Since(u.attempted), 0), true
	}
	if u.busy == StateWaitingForIdle && (!ok || u.opts.IdlePoll < wait) {
		wait, ok = u.opts.IdlePoll, true
	}
	return wait, ok
}

func (u *Updater) setBusy(state State) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.busy = state
}

// wanted is the release to install now, if any.
func (u *Updater) wanted() (string, bool) {
	automatic := u.automatic()
	if u.blocker() != BlockerNone {
		return "", false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	ok := u.differs(u.latest) && u.latest != u.failed && (u.forced || automatic)
	return u.latest, ok
}

// step takes the installation as far as it can go now, and reports whether the
// new program is in place.
func (u *Updater) step(ctx context.Context) bool {
	version, ok := u.wanted()
	if !ok || ctx.Err() != nil {
		u.discard()
		u.setBusy(StateUnknown)
		return false
	}
	if u.staged.version != version {
		u.discard()
		// Another process of this program may have replaced it already.
		if probe(ctx, u.opts.Binary, version) != nil {
			u.setBusy(StateDownloading)
			path, err := u.download(ctx, version)
			if err != nil {
				u.fail(ctx, version, err)
				return false
			}
			u.staged.path = path
		}
		u.staged.version = version
	}

	u.mu.Lock()
	forced := u.forced
	u.mu.Unlock()
	if !forced && u.opts.Idle != nil {
		idle, err := u.opts.Idle(ctx)
		if err != nil && ctx.Err() == nil {
			u.log.Warn("asking whether the program is idle", "error", err)
		}
		if err != nil || !idle {
			u.setBusy(StateWaitingForIdle)
			return false
		}
	}
	if u.opts.Prepare != nil {
		if err := u.opts.Prepare(ctx, version); err != nil {
			u.fail(ctx, version, fmt.Errorf("preparing to update: %w", err))
			return false
		}
	}
	if u.staged.path != "" {
		if err := swap(u.opts.Binary, u.staged.path); err != nil {
			u.fail(ctx, version, fmt.Errorf("replacing the program: %w", err))
			return false
		}
		u.staged.path = ""
	}
	u.setBusy(StateRestarting)
	u.log.Info("restarting into another version", "from", u.opts.Version, "to", version)
	return true
}

// download puts the program of the release version beside the running one.
func (u *Updater) download(ctx context.Context, version string) (path string, err error) {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	u.log.Info("downloading an update", "version", version)
	f, err := os.CreateTemp(filepath.Dir(u.opts.Binary), tempPattern())
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if err := u.opts.Releases.Fetch(ctx, version, u.opts.Key, f); err != nil {
		return "", err
	}
	if err := f.Chmod(0o755); err != nil { //nolint:gosec // A program.
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := probe(ctx, f.Name(), version); err != nil {
		return "", err
	}
	return f.Name(), nil
}

func (u *Updater) discard() {
	if u.staged.path != "" {
		_ = os.Remove(u.staged.path)
	}
	u.staged.version, u.staged.path = "", ""
}

func (u *Updater) fail(ctx context.Context, version string, err error) {
	u.discard()
	u.mu.Lock()
	u.busy = StateUnknown
	// A program that is shutting down has not failed.
	if ctx.Err() != nil {
		u.mu.Unlock()
		return
	}
	u.err, u.failed, u.forced = err, version, false
	u.mu.Unlock()
	u.log.Warn("updating", "version", version, "error", err)
}
