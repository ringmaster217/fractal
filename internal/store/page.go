package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/filter"
)

// Query is a list query. Its texts are trusted SQL, and values go in the Args.
type Query struct {
	Select filter.SQL   // the columns, without "SELECT"
	From   filter.SQL   // the tables and joins, without "FROM"
	Where  []filter.SQL // all must hold: access control, parent, the filter
	Order  filter.Order
}

// Scanner reads the columns of one row, those of Query.Select.
type Scanner interface {
	Scan(dest ...any) error
}

// pageRow scans a row's sort values along with its columns.
type pageRow struct {
	rows *sql.Rows
	keys []any
}

func (r *pageRow) Scan(dest ...any) error {
	dest = slices.Clip(dest)
	for i := range r.keys {
		dest = append(dest, &r.keys[i])
	}
	return r.rows.Scan(dest...)
}

// where is the WHERE clause for the conditions, or nothing if there is none.
// Each is put in parentheses, so that an OR in one cannot get round another.
func where(conditions []filter.SQL) filter.SQL {
	parts := make([]filter.SQL, 0, len(conditions))
	for _, c := range conditions {
		if c.Text != "" {
			parts = append(parts, filter.SQL{Text: "(" + c.Text + ")", Args: c.Args})
		}
	}
	all := filter.And(parts...)
	if all.Text != "" {
		all.Text = " WHERE " + all.Text
	}
	return all
}

// Page returns up to size rows that come after the cursor, each read by scan,
// and the cursor of the next page, which is nil on the last one. scan must call
// Scan once.
func Page[T any](ctx context.Context, q Querier, query Query, after filter.Cursor, size int,
	scan func(Scanner) (T, error),
) ([]T, *filter.Cursor, error) {
	if size < 1 {
		return nil, nil, apierr.Internal(fmt.Errorf("store: page size %d", size))
	}
	cond, err := query.Order.After(after)
	if err != nil {
		return nil, nil, err
	}
	columns := query.Order.Columns()
	cond = where(append(slices.Clip(query.Where), cond))
	text := "SELECT " + query.Select.Text + ", " + strings.Join(columns, ", ") +
		" FROM " + query.From.Text + cond.Text + " " + query.Order.Clause() + " LIMIT ?"
	// One row more than asked for, to tell whether there is another page.
	args := slices.Concat(query.Select.Args, query.From.Args, cond.Args, []any{size + 1})

	rows, err := q.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []T
	var next *filter.Cursor
	row := &pageRow{rows: rows, keys: make([]any, len(columns))}
	for rows.Next() {
		if len(out) == size {
			c := filter.NewCursor(slices.Clone(row.keys)) // those of the last row
			next = &c
			break
		}
		item, err := scan(row)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return out, next, nil
}

// Count returns how many rows the query has in all, for totalSize. It ignores
// Select and Order.
func Count(ctx context.Context, q Querier, query Query) (int, error) {
	cond := where(query.Where)
	var n int
	err := q.QueryRowContext(ctx, "SELECT count(*) FROM "+query.From.Text+cond.Text,
		slices.Concat(query.From.Args, cond.Args)...).Scan(&n)
	return n, err
}
