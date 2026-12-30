package events

import (
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/rpc/code"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/auth"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
	"github.com/ringmaster217/fractal/internal/store"
)

// The topics of spec section 11.4 that name no single resource.
const (
	TopicTranscodeJobs    = "transcodeJobs"
	TopicTranscodeTasks   = "transcodeTasks"
	TopicWorkers          = "workers"
	TopicLibraries        = "libraries"
	TopicCatalog          = "catalog"
	TopicCatalogMovies    = "catalog/movies"
	TopicCatalogTvShows   = "catalog/tvShows"
	TopicPlaybackSessions = "playbackSessions"
	TopicImageCache       = "imageCache"
	TopicSettings         = "settings"
	TopicStorageLocations = "storageLocations"
	TopicSystem           = "system"
)

// TranscodeJobTopic is the topic of one job.
func TranscodeJobTopic(id string) string { return TopicTranscodeJobs + "/" + id }

// WorkerTopic is the topic of one worker.
func WorkerTopic(id string) string { return TopicWorkers + "/" + id }

// WorkerPoolTopic is the topic of one pool.
func WorkerPoolTopic(id string) string { return "workerPools/" + id }

// LibraryTopic is the topic of one library.
func LibraryTopic(id string) string { return TopicLibraries + "/" + id }

// MovieTopic is the topic of one movie.
func MovieTopic(id string) string { return "movies/" + id }

// EpisodeTopic is the topic of one episode.
func EpisodeTopic(id string) string { return "episodes/" + id }

// WatchStatesTopic is the topic of a user's watch states.
func WatchStatesTopic(userID string) string { return "users/" + userID + "/watchStates" }

// PlaybackSessionsTopic is the topic of a user's streams.
func PlaybackSessionsTopic(userID string) string { return "users/" + userID + "/playbackSessions" }

func errUnknownTopic(topic string) *apierr.Error {
	return apierr.New(code.Code_INVALID_ARGUMENT, "%q is not a topic", topic)
}

// checkTopic returns the canonical form of a topic if p may subscribe to it.
// "users/me/…" names the caller.
func checkTopic(p *auth.Principal, topic string) (string, *apierr.Error) {
	parts := strings.Split(topic, "/")
	need := func(perm fractalv1.Permission) (string, *apierr.Error) {
		if !p.Has(perm) {
			return "", apierr.PermissionDenied("subscribing to %q needs the permission %s", topic, perm)
		}
		return topic, nil
	}
	switch len(parts) {
	case 1:
		switch topic {
		case TopicTranscodeJobs, TopicTranscodeTasks:
			return need(fractalv1.Permission_TRANSCODE_MANAGE)
		case TopicWorkers, TopicPlaybackSessions, TopicImageCache, TopicSettings, TopicStorageLocations:
			return need(fractalv1.Permission_SERVER_MANAGE)
		case TopicLibraries, TopicCatalog:
			return need(fractalv1.Permission_LIBRARY_READ)
		case TopicSystem:
			return topic, nil
		}
	case 2:
		if topic == TopicCatalogMovies || topic == TopicCatalogTvShows {
			return need(fractalv1.Permission_LIBRARY_READ)
		}
		if !store.ValidID(parts[1]) {
			break
		}
		switch parts[0] {
		case TopicTranscodeJobs:
			return need(fractalv1.Permission_TRANSCODE_MANAGE)
		case TopicWorkers, "workerPools":
			return need(fractalv1.Permission_SERVER_MANAGE)
		case TopicLibraries, "movies", "episodes":
			return need(fractalv1.Permission_LIBRARY_READ)
		}
	case 3:
		if parts[0] != "users" || !store.ValidID(parts[1]) || (parts[2] != "watchStates" && parts[2] != "playbackSessions") {
			break
		}
		if parts[1] == "me" {
			parts[1] = p.UserID
		}
		canonical := strings.Join(parts, "/")
		if parts[1] != p.UserID && !p.Has(fractalv1.Permission_SERVER_MANAGE) {
			return "", apierr.PermissionDenied("subscribing to %q needs the permission %s", topic, fractalv1.Permission_SERVER_MANAGE)
		}
		return canonical, nil
	}
	return "", errUnknownTopic(topic)
}

// visible reports whether p may be shown something of a library; "" is
// something that belongs to none.
func visible(p *auth.Principal, libraryID string) bool {
	return libraryID == "" || len(p.LibraryIDs) == 0 || slices.Contains(p.LibraryIDs, libraryID)
}
