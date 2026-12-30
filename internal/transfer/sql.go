package transfer

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/ringmaster217/fractal/internal/store"
)

// rows returns what a query finds, by column name. Blobs are in base64.
func rows(ctx context.Context, q store.Querier, query string, args ...any) ([]row, error) {
	found, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = found.Close() }()
	columns, err := found.Columns()
	if err != nil {
		return nil, err
	}
	var out []row
	for found.Next() {
		values := make([]any, len(columns))
		into := make([]any, len(columns))
		for i := range values {
			into[i] = &values[i]
		}
		if err := found.Scan(into...); err != nil {
			return nil, err
		}
		r := row{}
		for i, name := range columns {
			switch v := values[i].(type) {
			case nil:
			case []byte:
				r[name] = base64.StdEncoding.EncodeToString(v)
			default:
				r[name] = v
			}
		}
		out = append(out, r)
	}
	return out, found.Err()
}

// values returns what a record read from an archive holds for the columns,
// leaving out the ones it does not mention.
func values(r row, columns []string) (names []string, args []any, err error) {
	for _, name := range columns {
		v, ok := r[name]
		if !ok {
			continue
		}
		switch x := v.(type) {
		case json.Number:
			if n, err := x.Int64(); err == nil {
				v = n
			} else if f, err := x.Float64(); err == nil {
				v = f
			}
		case string:
			if blobColumns[name] {
				b, err := base64.StdEncoding.DecodeString(x)
				if err != nil {
					return nil, nil, fmt.Errorf("%s is not base64", name)
				}
				v = b
			}
		case bool, nil:
		default:
			return nil, nil, fmt.Errorf("%s is not a value", name)
		}
		names, args = append(names, name), append(args, v)
	}
	return names, args, nil
}

// insert writes a row. The table and column names are this package's own.
func insert(ctx context.Context, tx *sql.Tx, table string, names []string, args []any) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO "+table+" ("+strings.Join(names, ", ")+") VALUES (?"+
		strings.Repeat(", ?", len(names)-1)+")", args...)
	return err
}

// update changes the columns of the rows that where finds.
func update(ctx context.Context, tx *sql.Tx, table string, names []string, args []any, where string, whereArgs ...any) error {
	if len(names) == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, "UPDATE "+table+" SET "+strings.Join(names, " = ?, ")+" = ? WHERE "+where,
		slices.Concat(args, whereArgs)...)
	return err
}

// overwrite makes dst a copy of src.
func overwrite(dst, src proto.Message) {
	proto.Reset(dst)
	proto.Merge(dst, src)
}
