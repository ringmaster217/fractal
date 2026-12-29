// Package settings is the Settings singleton (spec section 7.1): its defaults,
// validation, storage, the write-only TMDB key, and a way for other packages
// to read the settings and to hear of a change.
//
// # Reading
//
// Service.Current returns the settings as the last start or update left them,
// from memory, so a consumer may call it as often as it likes. It returns a
// copy, which the caller may modify. Before Open it returns Defaults.
//
// # Hearing of changes
//
// Service.OnChange registers a function that is called, after the commit and in
// the order of the commits, with the old and new settings and the paths that
// differ. The paths have the shape of an update mask in proto names, for
// example "transcoding.hardware_acceleration.mode"; Change.Touches asks whether
// a path equals or is under a prefix. Subscribers run synchronously while the
// update lock is held, so they must return quickly (hand the work to a
// goroutine or a channel) and must never call Update, which would deadlock. A
// subscriber that panics is logged and does not stop the others.
//
// # Three views of the settings
//
// The stored view is what the settings table holds: the Settings message
// without server_name (kept in server_meta, where setup writes it and
// ServerInfo reads it), the TMDB key (its own column), etag and update_time.
//
// The internal view is what Current, Change and the cur argument of Update
// carry. It holds the TMDB key. Never log it, and never send it to a client.
//
// The resource view is what Get and Update return to API clients. The key is
// cleared and tmdb_api_key_set and tmdb_api_key_hint say whether there is one.
//
// # Unset means default
//
// Proto3 cannot tell an unset field from zero, and a masked field that the
// request leaves out is reset. So on every write and every load, a sub-message
// that is nil becomes its defaults, and a zero value whose default is not zero
// is replaced by the default (see normalise). Booleans cannot be told apart
// from unset, so they keep what was sent: clients mask leaf fields.
package settings
