// Package codec is the JSON mapping of API messages (spec sections 2.9 and
// 2.17) and the update mask.
package codec

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

func behaves(fd protoreflect.FieldDescriptor, want annotations.FieldBehavior) bool {
	b, _ := proto.GetExtension(fd.Options(), annotations.E_FieldBehavior).([]annotations.FieldBehavior)
	return slices.Contains(b, want)
}

// outputOnly reports whether clients may not write fd. etag is annotated
// OUTPUT_ONLY in the spec but has to reach the server (AIP-154).
func outputOnly(fd protoreflect.FieldDescriptor) bool {
	return fd.Name() != "etag" && behaves(fd, annotations.FieldBehavior_OUTPUT_ONLY)
}

// Marshal writes msg with default values and without INPUT_ONLY fields,
// keeping only what sel selects (nil selects everything). msg is not modified.
func Marshal(msg proto.Message, sel *Selection) ([]byte, error) {
	raw, err := protojson.MarshalOptions{EmitDefaultValues: true}.Marshal(msg)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, err
	}
	// protojson has already refused unresolvable Any values.
	prune(tree, msg.ProtoReflect().Descriptor(), sel)
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(tree); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

func prune(v any, md protoreflect.MessageDescriptor, sel *Selection) {
	obj, ok := v.(map[string]any)
	if !ok {
		return
	}
	if md.FullName() == "google.protobuf.Any" {
		// The fields of the packed message sit beside "@type". Well-known
		// types use a "value" key instead and have nothing to prune.
		url, _ := obj["@type"].(string)
		mt, err := protoregistry.GlobalTypes.FindMessageByURL(url)
		if err != nil || wellKnown(mt.Descriptor()) {
			return
		}
		md = mt.Descriptor()
		if md.FullName() == "google.protobuf.Any" {
			prune(obj["value"], md, sel) // an Any inside an Any
			return
		}
	} else if wellKnown(md) {
		return // Struct, Timestamp, ...: not described by their fields
	}
	fields := md.Fields()
	for key, val := range obj {
		fd := fields.ByJSONName(key)
		if fd == nil {
			continue // "@type"
		}
		sub, keep := sel.child(key)
		if !keep || behaves(fd, annotations.FieldBehavior_INPUT_ONLY) {
			delete(obj, key)
			continue
		}
		switch {
		case fd.IsMap():
			if m := fd.MapValue().Message(); m != nil {
				if entries, ok := val.(map[string]any); ok {
					for _, e := range entries {
						prune(e, m, nil)
					}
				}
			}
		case fd.Message() == nil:
		case fd.IsList():
			if list, ok := val.([]any); ok {
				for _, e := range list {
					prune(e, fd.Message(), sub)
				}
			}
		default:
			prune(val, fd.Message(), sub)
		}
	}
}

func wellKnown(md protoreflect.MessageDescriptor) bool {
	return md.ParentFile().Package() == "google.protobuf" && md.Name() != "Any"
}

// Selection is a parsed "fields" parameter: the selected JSON names. A nil
// child selects the whole field.
type Selection struct{ children map[string]*Selection }

func (s *Selection) child(name string) (*Selection, bool) {
	if s == nil {
		return nil, true
	}
	c, ok := s.children[name]
	return c, ok
}

// ParseFields checks a comma-separated list of dotted paths against md.
// "" and "*" select everything (nil).
func ParseFields(md protoreflect.MessageDescriptor, s string) (*Selection, error) {
	if s == "" || s == "*" {
		return nil, nil
	}
	root := &Selection{children: map[string]*Selection{}}
	for _, path := range strings.Split(s, ",") {
		node, m := root, md
		parts := strings.Split(strings.TrimSpace(path), ".")
		for i, part := range parts {
			var fd protoreflect.FieldDescriptor
			if m != nil {
				fd = field(m, part)
			}
			if fd == nil {
				return nil, apierr.InvalidField("fields", "unknown field %q", path)
			}
			name := fd.JSONName()
			child, seen := node.children[name]
			if i == len(parts)-1 {
				node.children[name] = nil
				break
			}
			if seen && child == nil {
				break // the whole field is already selected
			}
			if child == nil {
				child = &Selection{children: map[string]*Selection{}}
				node.children[name] = child
			}
			node, m = child, nil
			if !fd.IsMap() && fd.Message() != nil && fd.Message().ParentFile().Package() != "google.protobuf" {
				m = fd.Message()
			}
		}
	}
	return root, nil
}

// field finds a field by its JSON or proto name.
func field(md protoreflect.MessageDescriptor, name string) protoreflect.FieldDescriptor {
	if fd := md.Fields().ByJSONName(name); fd != nil {
		return fd
	}
	return md.Fields().ByName(protoreflect.Name(name))
}

// Unmarshal decodes strictly: unknown fields and enum names are errors.
func Unmarshal(data []byte, msg proto.Message) error {
	if err := protojson.Unmarshal(data, msg); err != nil {
		// protobuf-go varies its "proto:" prefix with non-breaking spaces.
		m := strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(err.Error(), "\u00a0", " "), "proto:"))
		return apierr.InvalidArgument("invalid request body: %s", m)
	}
	return nil
}

// ClearOutputOnly clears, at any depth, the fields clients may not write.
func ClearOutputOnly(msg proto.Message) { clearOutputOnly(msg.ProtoReflect()) }

func clearOutputOnly(m protoreflect.Message) {
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case outputOnly(fd):
			m.Clear(fd)
		case fd.IsMap():
			if fd.MapValue().Message() != nil {
				v.Map().Range(func(_ protoreflect.MapKey, e protoreflect.Value) bool {
					clearOutputOnly(e.Message())
					return true
				})
			}
		case fd.Message() == nil:
		case fd.IsList():
			for i, l := 0, v.List(); i < l.Len(); i++ {
				clearOutputOnly(l.Get(i).Message())
			}
		default:
			clearOutputOnly(v.Message())
		}
		return true
	})
}
