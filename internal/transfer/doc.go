// Package transfer makes export archives and imports them (spec section 7.10).
//
// An archive is a zstd-compressed tar of manifest.json, one NDJSON file for
// each kind of record, and the subtitle files. Records that belong to a movie,
// episode or show name it by the ID it had; items.ndjson and shows.ndjson say
// what that was, so that an import can find it in another catalog by
// library-relative path or provider ID.
//
// Configuration is imported through the services that own it, which validate
// it. Everything else is written in one transaction, which a validation pass
// rolls back.
package transfer
