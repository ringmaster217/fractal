package filter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

type term struct {
	column        string
	desc, notNull bool
}

// Order is a total order over the rows of a Schema.
type Order struct{ terms []term }

// Order parses orderBy ("priority desc, createTime"); "" selects DefaultOrder.
// The Key expressions are always appended, ascending.
func (s *Schema) Order(orderBy string) (Order, error) {
	if strings.TrimSpace(orderBy) == "" {
		orderBy = s.DefaultOrder
	}
	var o Order
	seen := map[string]bool{}
	if strings.TrimSpace(orderBy) != "" {
		for _, part := range strings.Split(orderBy, ",") {
			words := strings.Fields(part)
			if len(words) == 0 || len(words) > 2 || (len(words) == 2 && words[1] != "desc" && words[1] != "asc") {
				return Order{}, apierr.InvalidField("orderBy", "expected \"field\" or \"field desc\"")
			}
			f, ok := s.field(words[0])
			if !ok || !f.Sortable || f.List != nil {
				return Order{}, apierr.InvalidField("orderBy", "cannot sort by %q", words[0])
			}
			col := f.Column
			if f.SortColumn != "" {
				col = f.SortColumn
			}
			if seen[col] {
				return Order{}, apierr.InvalidField("orderBy", "%q is given twice", words[0])
			}
			seen[col] = true
			o.terms = append(o.terms, term{col, len(words) == 2 && words[1] == "desc", f.NotNull})
		}
	}
	for _, k := range s.Key {
		if !seen[k] {
			o.terms = append(o.terms, term{column: k, notNull: true})
		}
	}
	return o, nil
}

// Columns are the sort expressions, whose values make up a Cursor.
func (o Order) Columns() []string {
	out := make([]string, len(o.terms))
	for i, t := range o.terms {
		out[i] = t.column
	}
	return out
}

// Clause is the ORDER BY clause, without arguments.
func (o Order) Clause() string {
	parts := make([]string, len(o.terms))
	for i, t := range o.terms {
		parts[i] = t.column
		if t.desc {
			parts[i] += " DESC"
		}
	}
	return "ORDER BY " + strings.Join(parts, ", ")
}

// After is the condition selecting the rows that sort after c. SQLite sorts
// NULL before everything else, and a comparison with NULL is never true, so
// row values cannot be used.
func (o Order) After(c Cursor) (SQL, error) {
	if c.values == nil {
		return SQL{}, nil
	}
	if len(c.values) != len(o.terms) {
		return SQL{}, apierr.InvalidField("pageToken", "does not match the ordering")
	}
	var alternatives []SQL
	var equal []SQL // the earlier terms are all equal
	for i, t := range o.terms {
		v := c.values[i]
		var after SQL
		switch {
		case v == nil && !t.desc:
			after = SQL{Text: t.column + " IS NOT NULL"}
		case v == nil: // nothing sorts below NULL
		case !t.desc:
			after = SQL{t.column + " > ?", []any{v}}
		case t.notNull:
			after = SQL{t.column + " < ?", []any{v}}
		default:
			after = SQL{"(" + t.column + " < ? OR " + t.column + " IS NULL)", []any{v}}
		}
		if after.Text != "" {
			alternatives = append(alternatives, And(append(append([]SQL{}, equal...), after)...))
		}
		equal = append(equal, SQL{t.column + " IS ?", []any{v}})
	}
	if len(alternatives) == 0 {
		return SQL{Text: "0"}, nil
	}
	out := join(" OR ", alternatives)
	// A plain bound on the first term lets SQLite seek in an index.
	first, v := o.terms[0], c.values[0]
	var bound SQL
	switch {
	case v != nil && !first.desc:
		bound = SQL{first.column + " >= ?", []any{v}}
	case v != nil && first.notNull:
		bound = SQL{first.column + " <= ?", []any{v}}
	case v == nil && first.desc:
		bound = SQL{Text: first.column + " IS NULL"}
	}
	return And(bound, out), nil
}

// Cursor is the sort values of the last row of a page. The zero value means
// the start. It comes back from the client, so it is only ever bound as
// arguments.
type Cursor struct{ values []any }

// NewCursor makes a cursor from the values scanned from Order.Columns.
func NewCursor(values []any) Cursor { return Cursor{values} }

// MarshalJSON refuses values that would not come back as they were, which
// would repeat or skip rows.
func (c Cursor) MarshalJSON() ([]byte, error) {
	for _, v := range c.values {
		switch v := v.(type) {
		case nil, int64, float64:
		case string:
			if !utf8.ValidString(v) {
				return nil, errors.New("cursor: stored text is not valid UTF-8")
			}
		default:
			return nil, fmt.Errorf("cursor: unexpected %T", v)
		}
	}
	return json.Marshal(c.values)
}

func (c *Cursor) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var values []any
	if err := dec.Decode(&values); err != nil {
		return err
	}
	for i, v := range values {
		switch v := v.(type) {
		case nil, string:
		case json.Number:
			if n, err := v.Int64(); err == nil {
				values[i] = n
			} else if f, err := v.Float64(); err == nil {
				values[i] = f
			} else {
				return err
			}
		default:
			return fmt.Errorf("unexpected %T in cursor", v)
		}
	}
	c.values = values
	return nil
}
