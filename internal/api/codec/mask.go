package codec

import (
	"slices"
	"strings"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// ApplyUpdate copies the fields named by mask from src to dst (same type) and
// returns the proto-name paths it applied.
//
// The mask is required, and all of it is checked before dst changes. Paths use
// JSON or proto names, and only singular messages can be entered: lists, maps
// and well-known types are replaced whole. A masked field that src does not set
// is reset to its default. Paths the client may not write (id, etag and
// OUTPUT_ONLY fields) are ignored, and OUTPUT_ONLY values directly inside a
// replaced message survive. A new value for an IMMUTABLE field is an error.
//
// REQUIRED is not enforced: validate the merged dst, which should be a copy so
// that it can still be rejected.
func ApplyUpdate(dst, src proto.Message, mask *fieldmaskpb.FieldMask) ([]string, error) {
	if len(mask.GetPaths()) == 0 {
		return nil, apierr.InvalidField("updateMask", "is required")
	}
	src = proto.Clone(src) // dst may then take src's lists and messages as they are
	var applied []string
	// Check every path before changing dst.
	var chains [][]protoreflect.FieldDescriptor
	for _, path := range mask.GetPaths() {
		chain, ignore, err := resolve(dst.ProtoReflect().Descriptor(), path)
		if err != nil {
			return nil, err
		}
		if ignore {
			continue
		}
		last := chain[len(chain)-1]
		if behaves(last, annotations.FieldBehavior_IMMUTABLE) {
			a, b := lookup(dst.ProtoReflect(), chain), lookup(src.ProtoReflect(), chain)
			if !a.Equal(b) {
				return nil, apierr.InvalidField(path, "cannot be changed")
			}
			continue
		}
		chains = append(chains, chain)
	}
	for _, chain := range chains {
		apply(dst.ProtoReflect(), src.ProtoReflect(), chain)
		names := make([]string, len(chain))
		for i, fd := range chain {
			names[i] = string(fd.Name())
		}
		if name := strings.Join(names, "."); !slices.Contains(applied, name) {
			applied = append(applied, name)
		}
	}
	return applied, nil
}

// resolve looks up a dotted path. ignore is true if the client may not write it.
func resolve(md protoreflect.MessageDescriptor, path string) (chain []protoreflect.FieldDescriptor, ignore bool, err error) {
	for _, part := range strings.Split(strings.TrimSpace(path), ".") {
		var fd protoreflect.FieldDescriptor
		if md != nil {
			fd = field(md, part)
		}
		if fd == nil {
			return nil, false, apierr.InvalidField("updateMask", "unknown field %q", path)
		}
		chain = append(chain, fd)
		// A resource's own id never changes (spec section 1.3), and most
		// messages do not mark it IDENTIFIER.
		ownID := len(chain) == 1 && fd.Name() == "id"
		if ownID || fd.Name() == "etag" || outputOnly(fd) || behaves(fd, annotations.FieldBehavior_IDENTIFIER) {
			ignore = true
		}
		// Only singular messages of our own can be entered: lists, maps and
		// well-known types are replaced as a whole.
		md = nil
		if !fd.IsList() && !fd.IsMap() && fd.Message() != nil && fd.Message().ParentFile().Package() != "google.protobuf" {
			md = fd.Message()
		}
	}
	return chain, ignore, nil
}

// lookup returns the value at chain, or the default if a parent is unset.
func lookup(m protoreflect.Message, chain []protoreflect.FieldDescriptor) protoreflect.Value {
	for _, fd := range chain[:len(chain)-1] {
		m = m.Get(fd).Message()
	}
	return m.Get(chain[len(chain)-1])
}

func apply(dst, src protoreflect.Message, chain []protoreflect.FieldDescriptor) {
	fd := chain[0]
	if len(chain) > 1 {
		// Don't create empty parents just to clear something inside them.
		if !src.Has(fd) && !dst.Has(fd) {
			return
		}
		apply(dst.Mutable(fd).Message(), src.Get(fd).Message(), chain[1:])
		return
	}
	replacesMessage := fd.Message() != nil && !fd.IsList() && !fd.IsMap()
	if replacesMessage && dst.Has(fd) {
		// The server's OUTPUT_ONLY values inside the old message survive.
		old := dst.Get(fd).Message()
		next := src.NewField(fd).Message()
		if src.Has(fd) {
			next = src.Get(fd).Message()
		}
		kept := false
		old.Range(func(f protoreflect.FieldDescriptor, v protoreflect.Value) bool {
			if outputOnly(f) {
				next.Set(f, v)
				kept = true
			}
			return true
		})
		if src.Has(fd) || kept {
			dst.Set(fd, protoreflect.ValueOfMessage(next))
			return
		}
		dst.Clear(fd)
		return
	}
	if src.Has(fd) {
		dst.Set(fd, src.Get(fd))
	} else {
		dst.Clear(fd)
	}
}
