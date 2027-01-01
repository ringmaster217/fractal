package transfer

// Tables whose rows are copied column by column. Only the columns listed are
// written to an archive or read from one.

// The metadata of titles that a lookup or a person gives them.
var (
	movieColumns = []string{
		"title", "sort_title", "original_title", "overview", "tagline", "release_date", "runtime", "genres", "studios",
		"content_rating", "tmdb_id", "imdb_id", "metadata_state", "metadata_locked",
	}
	showColumns = []string{
		"title", "sort_title", "overview", "first_air_date", "last_air_date", "status", "genres", "networks",
		"content_rating", "tmdb_id", "tvdb_id", "metadata_state", "metadata_locked",
	}
	seasonColumns  = []string{"title", "overview", "air_date", "tmdb_id", "metadata_locked"}
	episodeColumns = []string{"title", "overview", "air_date", "runtime", "tmdb_id", "metadata_state", "metadata_locked"}

	poolColumns = []string{
		"id", "display_name", "enabled", "max_workers", "registration_ttl", "default_labels", "default_max_tasks",
		"create_time", "update_time",
	}
	poolSecrets   = []string{"token_hash", "token_prefix", "token_expire_time"}
	workerColumns = []string{"id", "display_name", "enabled", "labels", "admin_max_tasks", "create_time", "update_time"}
	workerSecrets = []string{"registration_hash"}

	jobColumns = []string{
		"id", "profile_ids", "include_transcription", "include_trickplay", "include_marker_detection", "storage_location_id",
		"estimated_output_bytes", "priority", "state", "cancelled", "progress_percent", "task_count", "succeeded_count",
		"failed_count", "skipped_count", "error", "batch_id", "creator_id", "create_time", "start_time", "end_time",
		"update_time",
	}
	taskColumns = []string{
		"position", "type", "profile_id", "profile_name", "stream_index", "spec", "result", "progress", "progress_percent",
		"state", "skip_reason", "attempt_count", "max_attempts", "error", "create_time", "start_time", "end_time",
		"update_time", "hardware_from_server",
	}
)

// blobColumns are written to an archive in base64.
var blobColumns = map[string]bool{"error": true}
