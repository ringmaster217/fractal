package filter

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// SQL is a fragment of a statement and the values of its "?" placeholders.
type SQL struct {
	Text string
	Args []any
}

// And joins the fragments that are not empty. The result is empty if all are.
func And(parts ...SQL) SQL { return join(" AND ", parts) }

func join(op string, parts []SQL) SQL {
	var texts []string
	var args []any
	for _, p := range parts {
		if p.Text == "" {
			continue
		}
		texts = append(texts, p.Text)
		args = append(args, p.Args...)
	}
	switch len(texts) {
	case 0:
		return SQL{}
	case 1:
		return SQL{texts[0], args}
	}
	return SQL{"(" + strings.Join(texts, op) + ")", args}
}

// Type says how a field's value is written in a filter and stored.
type Type int

const (
	String    Type = iota + 1 // TEXT
	Int                       // INTEGER
	Float                     // REAL
	Bool                      // INTEGER 0 or 1
	Timestamp                 // INTEGER, Unix microseconds
	Date                      // TEXT, YYYY-MM-DD
	Duration                  // INTEGER, microseconds
	Enum                      // INTEGER, the value's proto number
	EnumName                  // TEXT, the value's proto name (inside stored JSON)
)

// FoldFunc is the SQL function, registered by the store, that applies Fold.
const FoldFunc = "fractal_fold"

// Fold maps text to the form in which ":" compares it.
func Fold(s string) string { return strings.ToLower(strings.ToUpper(s)) }

// Field describes one filterable or sortable field.
type Field struct {
	// Column is a trusted SQL expression without placeholders.
	Column string
	Type   Type
	Enum   protoreflect.EnumDescriptor // for Enum and EnumName
	// List is set when the value is reached through a repeated field.
	List *List
	// Sortable allows the field in orderBy. SortColumn overrides Column there.
	Sortable   bool
	SortColumn string
	// NotNull promises that the sort expression is never NULL.
	NotNull bool
	// Rewrite replaces a string value before use, for example "me".
	Rewrite func(string) string
}

// List says where the elements of a repeated field are.
type List struct {
	From  string // "json_each(m.genres) AS g" or "movie_cast AS c"
	Where string // "c.movie_id = m.id"; "" for json_each
	// Member marks a field of the elements (cast.personId), which takes every
	// operator. Without it the field is the list itself and takes only ":".
	Member bool
}

// Schema describes what one list method can filter and sort by.
type Schema struct {
	Fields map[string]Field // keyed by JSON path: "userState.played"
	// Key is the expressions, never NULL, that identify a row. They break ties.
	Key          []string
	DefaultOrder string // orderBy syntax; "" sorts by Key alone
}

// Limits on a filter.
const (
	MaxLength       = 8192
	MaxRestrictions = 100
	MaxDepth        = 32
)

func (s *Schema) field(name string) (Field, bool) {
	f, ok := s.Fields[jsonPath(name)]
	return f, ok
}

// jsonPath turns proto names (sort_title) into JSON names (sortTitle).
func jsonPath(name string) string {
	if !strings.Contains(name, "_") {
		return name
	}
	var b strings.Builder
	upper := false
	for _, r := range name {
		switch {
		case r == '_':
			upper = true
			continue
		case upper:
			r = unicode.ToUpper(r)
		}
		upper = false
		b.WriteRune(r)
	}
	return b.String()
}

type kind int

const (
	eof kind = iota
	lparen
	rparen
	comparator
	word
	quoted
)

type token struct {
	kind kind
	text string
	pos  int
}

const special = "()=!<>:\"'"

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func errorf(pos int, format string, args ...any) error {
	return apierr.InvalidField("filter", "at byte "+strconv.Itoa(pos)+": "+format, args...)
}

func lex(s string) ([]token, error) {
	var out []token
	for i := 0; i < len(s); {
		c, start := s[i], i
		switch {
		case isSpace(c):
			i++
		case c == '(':
			out = append(out, token{lparen, "(", i})
			i++
		case c == ')':
			out = append(out, token{rparen, ")", i})
			i++
		case c == '=' || c == ':':
			out = append(out, token{comparator, string(c), i})
			i++
		case c == '<' || c == '>' || c == '!':
			i++
			if i < len(s) && s[i] == '=' {
				i++
			} else if c == '!' {
				return nil, errorf(start, `expected "!="`)
			}
			out = append(out, token{comparator, s[start:i], start})
		case c == '"' || c == '\'':
			var b strings.Builder
			for i++; ; i++ {
				if i >= len(s) {
					return nil, errorf(start, "unterminated string")
				}
				if s[i] == c {
					break
				}
				if s[i] == '\\' {
					i++
					if i >= len(s) || (s[i] != '\\' && s[i] != '"' && s[i] != '\'') {
						return nil, errorf(start, "unsupported escape in string")
					}
				}
				b.WriteByte(s[i])
			}
			i++
			out = append(out, token{quoted, b.String(), start})
		default:
			for i < len(s) && !isSpace(s[i]) && !strings.ContainsRune(special, rune(s[i])) {
				i++
			}
			out = append(out, token{word, s[start:i], start})
		}
	}
	return append(out, token{eof, "", len(s)}), nil
}

func keyword(t token) bool {
	return t.kind == word && (t.text == "AND" || t.text == "OR" || t.text == "NOT")
}

type parser struct {
	schema       *Schema
	tokens       []token
	i            int
	depth        int
	restrictions int
}

func (p *parser) peek() token { return p.tokens[p.i] }

func (p *parser) next() token {
	t := p.tokens[p.i]
	if t.kind != eof {
		p.i++
	}
	return t
}

func (p *parser) accept(word_ string) bool {
	if t := p.peek(); t.kind == word && t.text == word_ {
		p.i++
		return true
	}
	return false
}

// Filter compiles a filter to a condition. An empty filter gives an empty SQL.
func (s *Schema) Filter(expr string) (SQL, error) {
	if len(expr) > MaxLength {
		return SQL{}, apierr.InvalidField("filter", "is longer than %d bytes", MaxLength)
	}
	if !utf8.ValidString(expr) || strings.ContainsRune(expr, 0) {
		return SQL{}, apierr.InvalidField("filter", "is not valid text")
	}
	tokens, err := lex(expr)
	if err != nil {
		return SQL{}, err
	}
	if tokens[0].kind == eof {
		return SQL{}, nil
	}
	p := &parser{schema: s, tokens: tokens}
	out, err := p.expression()
	if err != nil {
		return SQL{}, err
	}
	if t := p.peek(); t.kind != eof {
		return SQL{}, errorf(t.pos, "expected AND, OR or the end, found %q", t.text)
	}
	return out, nil
}

// expression is a sequence of factors joined by AND.
func (p *parser) expression() (SQL, error) {
	var parts []SQL
	for {
		f, err := p.factor()
		if err != nil {
			return SQL{}, err
		}
		parts = append(parts, f)
		if !p.accept("AND") {
			return join(" AND ", parts), nil
		}
	}
}

// factor is a sequence of terms joined by OR, which in AIP-160 binds tighter
// than AND.
func (p *parser) factor() (SQL, error) {
	var parts []SQL
	for {
		t, err := p.term()
		if err != nil {
			return SQL{}, err
		}
		parts = append(parts, t)
		if !p.accept("OR") {
			return join(" OR ", parts), nil
		}
	}
}

func (p *parser) term() (SQL, error) {
	not := p.accept("NOT")
	var out SQL
	var err error
	if open := p.peek(); open.kind == lparen {
		p.next()
		if p.depth++; p.depth > MaxDepth {
			return SQL{}, errorf(open.pos, "nested too deeply")
		}
		if out, err = p.expression(); err != nil {
			return SQL{}, err
		}
		if t := p.next(); t.kind != rparen {
			return SQL{}, errorf(t.pos, `expected ")"`)
		}
		p.depth--
	} else if out, err = p.restriction(); err != nil {
		return SQL{}, err
	}
	if not {
		out.Text = "NOT (" + out.Text + ")"
	}
	return out, nil
}

func (p *parser) restriction() (SQL, error) {
	if p.restrictions++; p.restrictions > MaxRestrictions {
		return SQL{}, errorf(p.peek().pos, "more than %d comparisons", MaxRestrictions)
	}
	name := p.next()
	if name.kind != word || keyword(name) {
		return SQL{}, errorf(name.pos, "expected a field name")
	}
	f, ok := p.schema.field(name.text)
	if !ok {
		return SQL{}, errorf(name.pos, "unknown field %q", name.text)
	}
	op := p.next()
	if op.kind != comparator {
		return SQL{}, errorf(op.pos, "expected a comparison after %q", name.text)
	}
	value := p.next()
	if (value.kind != word && value.kind != quoted) || keyword(value) {
		return SQL{}, errorf(value.pos, "expected a value")
	}
	if value.kind == word && value.text == "*" {
		return SQL{}, errorf(value.pos, "presence tests are not supported")
	}
	if !allowed(f, op.text) {
		return SQL{}, errorf(op.pos, "%q does not support %q", name.text, op.text)
	}
	text := value.text
	if f.Rewrite != nil {
		text = f.Rewrite(text)
	}
	v, ok := parse(f, text)
	if !ok {
		return SQL{}, errorf(value.pos, "invalid value for %q", name.text)
	}
	return compare(f, op.text, v), nil
}

func allowed(f Field, op string) bool {
	switch {
	case f.List != nil && !f.List.Member:
		return op == ":"
	case op == ":":
		return f.Type == String || f.List != nil
	case op == "=" || op == "!=":
		return true
	}
	switch f.Type {
	case Bool, Enum, EnumName:
		return false
	}
	return true
}

func parse(f Field, s string) (any, bool) {
	switch f.Type {
	case String:
		return s, true
	case Int:
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	case Float:
		n, err := strconv.ParseFloat(s, 64)
		return n, err == nil && !math.IsNaN(n) && !math.IsInf(n, 0)
	case Bool:
		return s == "true", s == "true" || s == "false"
	case Timestamp:
		t, err := time.Parse(time.RFC3339Nano, s)
		return t.UnixMicro(), err == nil
	case Date:
		_, err := time.Parse(time.DateOnly, s)
		return s, err == nil
	case Duration:
		return parseDuration(s)
	case Enum, EnumName:
		v := f.Enum.Values().ByName(protoreflect.Name(s))
		if v == nil {
			return nil, false
		}
		if f.Type == EnumName {
			return s, true
		}
		return int64(v.Number()), true
	}
	return nil, false
}

// parseDuration reads the JSON form of google.protobuf.Duration: "-2.5s".
func parseDuration(s string) (any, bool) {
	n, ok := strings.CutSuffix(s, "s")
	if !ok || n == "" || strings.Trim(n, "-.0123456789") != "" {
		return nil, false
	}
	d, err := time.ParseDuration(s)
	return d.Microseconds(), err == nil
}

// compare builds a condition that is always true or false, never NULL, so that
// NOT means what it says for rows where the field is unset.
func compare(f Field, op string, v any) SQL {
	negate := op == "!="
	if negate {
		op = "="
	}
	col := f.Column
	var c SQL
	switch {
	case op == "=" || (op == ":" && (f.List != nil && !f.List.Member || f.Type != String)):
		// ":" on a list of strings matches a whole element, ignoring case.
		if op == ":" && f.Type == String {
			c = SQL{"(" + col + " IS NOT NULL AND " + FoldFunc + "(" + col + ") = ?)", []any{Fold(v.(string))}}
		} else {
			c = SQL{col + " IS ?", []any{v}}
		}
	case op == ":":
		c = SQL{"(" + col + " IS NOT NULL AND instr(" + FoldFunc + "(" + col + "), ?) > 0)", []any{Fold(v.(string))}}
	default:
		c = SQL{"(" + col + " IS NOT NULL AND " + col + " " + op + " ?)", []any{v}}
	}
	if l := f.List; l != nil {
		where := c.Text
		if l.Where != "" {
			where = l.Where + " AND " + where
		}
		c.Text = "EXISTS (SELECT 1 FROM " + l.From + " WHERE " + where + ")"
	}
	if negate {
		c.Text = "NOT (" + c.Text + ")"
	}
	return c
}
