// Package store is the SQLite database: connections, migrations, IDs, value
// conversion and keyset paging. Tests open a database with storetest.Open.
//
// # Schema conventions
//
// Every table follows these, because package filter compiles literals to
// exactly these forms.
//
//   - All tables are STRICT.
//   - Proto strings are TEXT NOT NULL, defaulting to the empty string. Booleans
//     are INTEGER 0 or 1.
//   - Enums are INTEGER, the proto number. Timestamps and durations are INTEGER
//     microseconds, NULL when unset (Micros, DurationMicros). Dates are TEXT
//     YYYY-MM-DD, NULL when unset (DateString).
//   - A repeated scalar is TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(col)),
//     written as [] and never as an empty string or null. A repeated message
//     that is filtered or joined is a child table with an index on the parent
//     ID.
//   - JSON written by protojson holds enums as names (filter.EnumName), int64 as
//     strings (do not declare those filter.Int without a CAST) and lowerCamel
//     keys.
//   - Text must be valid UTF-8, or a page cursor cannot carry it.
//   - An index that serves a sort ends with the key, ascending:
//     (release_date, id), (last_played_time DESC, item_id),
//     (priority DESC, create_time, id).
//   - Case-insensitive title sorting uses a stored sort-key column, named by
//     filter.Field.SortColumn, not a function in ORDER BY.
//
// # Migrations
//
// Schema changes are new migrations/NNNN_name.sql files, numbered from 1 without
// gaps and run by github.com/pressly/goose. A migration that has been released
// is never edited, and there are no down migrations.
//
// A file starts with "-- +goose Up". goose ends a statement at a line that ends
// in a semicolon, so one with semicolons inside it, such as CREATE TRIGGER,
// goes between "-- +goose StatementBegin" and "-- +goose StatementEnd". Do not
// use "-- +goose NO TRANSACTION": a failure would leave half a migration.
//
// # Listing
//
// A list method declares a filter.Schema and pages with Page. Every error is
// checked; some are elided here.
//
//	var movieSchema = &filter.Schema{Fields: map[string]filter.Field{ ... },
//		Key: []string{"m.id"}, DefaultOrder: "sortTitle"}
//
//	size, err := api.PageSize(req.PageSize)
//	cond, err := movieSchema.Filter(req.Filter)
//	order, err := movieSchema.Order(req.OrderBy)
//	var after filter.Cursor
//	err = api.DecodePageToken(r, req.PageToken, &after)
//	err = db.Read(r.Context(), func(tx *sql.Tx) error {
//		q := store.Query{
//			Select: filter.SQL{Text: "m.id, m.title"},
//			From: filter.SQL{
//				Text: "movies AS m LEFT JOIN watch_states AS w ON w.item_id = m.id AND w.user_id = ?",
//				Args: []any{userID},
//			},
//			Where: []filter.SQL{acl, cond},
//			Order: order,
//		}
//		items, next, err = store.Page(r.Context(), tx, q, after, size, scanMovie)
//		total, err = store.Count(r.Context(), tx, q)
//		...
//	})
//	if next != nil {
//		resp.NextPageToken, err = api.EncodePageToken(r, next)
//	}
//
// The cursor is controlled by the client: it is only ever bound as arguments,
// and access control is in Where, independent of it.
package store
