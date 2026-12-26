package api

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// BindQuery sets the fields of req named by the query string. Parameters that
// req has no field for are errors, so that a misspelt validateOnly cannot turn
// a dry run into a real one.
func BindQuery(r *http.Request, req proto.Message) error {
	// Not r.URL.Query, which silently drops what it cannot parse.
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return apierr.InvalidArgument("malformed query string")
	}
	m := req.ProtoReflect()
	fields := m.Descriptor().Fields()
	set := map[protoreflect.FieldNumber]bool{}
	for name, values := range query {
		// A proto string cannot hold these, and would fail to encode later.
		if !utf8.ValidString(name) || slices.ContainsFunc(values, func(v string) bool { return !utf8.ValidString(v) }) {
			return apierr.InvalidField(name, "is not valid UTF-8")
		}
		if name == "fields" { // Unary's, not the request's
			if len(values) != 1 {
				return apierr.InvalidField(name, "given more than once")
			}
			continue
		}
		fd := fields.ByJSONName(name)
		if fd == nil {
			fd = fields.ByName(protoreflect.Name(name))
		}
		if fd == nil || fd.IsMap() {
			return apierr.InvalidField(name, "unknown query parameter")
		}
		if set[fd.Number()] {
			return apierr.InvalidField(name, "given more than once")
		}
		set[fd.Number()] = true
		if fd.IsList() {
			list := m.Mutable(fd).List()
			list.Truncate(0)
			for _, value := range values {
				for _, item := range strings.Split(value, ",") {
					v, ok := parseValue(fd, list.NewElement, item)
					if !ok {
						return apierr.InvalidField(name, "invalid value %q", item)
					}
					list.Append(v)
				}
			}
			continue
		}
		if len(values) != 1 {
			return apierr.InvalidField(name, "given more than once")
		}
		v, ok := parseValue(fd, func() protoreflect.Value { return m.NewField(fd) }, values[0])
		if !ok {
			return apierr.InvalidField(name, "invalid value %q", values[0])
		}
		m.Set(fd, v)
	}
	return nil
}

// parseValue reads one query value. empty makes a new message value.
func parseValue(fd protoreflect.FieldDescriptor, empty func() protoreflect.Value, s string) (protoreflect.Value, bool) {
	var none protoreflect.Value
	switch fd.Kind() {
	case protoreflect.StringKind:
		return protoreflect.ValueOfString(s), true
	case protoreflect.BoolKind:
		return protoreflect.ValueOfBool(s == "true"), s == "true" || s == "false"
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		n, err := strconv.ParseInt(s, 10, 32)
		return protoreflect.ValueOfInt32(int32(n)), err == nil
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		n, err := strconv.ParseInt(s, 10, 64)
		return protoreflect.ValueOfInt64(n), err == nil
	case protoreflect.DoubleKind:
		n, err := strconv.ParseFloat(s, 64)
		return protoreflect.ValueOfFloat64(n), err == nil
	case protoreflect.EnumKind:
		v := fd.Enum().Values().ByName(protoreflect.Name(s))
		if v == nil {
			return none, false
		}
		return protoreflect.ValueOfEnum(v.Number()), true
	case protoreflect.MessageKind:
		v := empty()
		switch fd.Message().FullName() {
		case "google.protobuf.FieldMask":
			// Not protojson, which rejects proto names; codec resolves both.
			paths := v.Message().Mutable(fd.Message().Fields().ByName("paths")).List()
			for _, p := range strings.Split(s, ",") {
				if p != "" {
					paths.Append(protoreflect.ValueOfString(p))
				}
			}
			return v, true
		case "google.protobuf.Duration", "google.protobuf.Timestamp":
			err := protojson.Unmarshal([]byte(strconv.Quote(s)), v.Message().Interface())
			return v, err == nil
		}
	}
	return none, false
}
