// Package storage is the storage locations (spec section 7.8): the directories
// that renditions are written to, and whether each can be used.
//
// # The marker
//
// A drive that is not mounted leaves an empty, writable mount point, and output
// would silently fill the system disk. {path}/.fractal-storage holds the ID of
// the location, and a directory without it is UNREACHABLE. It is written only
// when a location is created, its path changes, or a client re-adopts the
// directory with an update whose mask is "path" alone. Anyone who can write to
// the directory can put something under that name, so it is replaced by rename,
// never opened for writing, and read only if it is a small regular file.
//
// # Locks
//
// The service mutex serialises Create, Update and Delete, and may be held while
// a marker is written. The cached health has a lock of its own that is never
// held across a disk or database call, so reads do not wait for a dead mount.
// Every disk call is bounded (fsaccess.Do), and none is made inside a database
// transaction.
package storage
