package settings

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// diff returns the paths, in proto names, at which a and b differ. It enters
// singular messages (Settings and its sub-messages) and compares everything
// else whole (lists, maps, durations and scalars), so a path has the shape of
// an update mask. A TMDB key that changed shows as the path tmdb_api_key, never
// as its value.
func diff(a, b proto.Message) []string {
	var paths []string
	diffInto(&paths, "", a.ProtoReflect(), b.ProtoReflect())
	return paths
}

func diffInto(paths *[]string, prefix string, a, b protoreflect.Message) {
	fields := a.Descriptor().Fields()
	for i := range fields.Len() {
		fd := fields.Get(i)
		path := prefix + string(fd.Name())
		va, vb := a.Get(fd), b.Get(fd)
		if fd.Message() != nil && !fd.IsList() && !fd.IsMap() && fd.Message().ParentFile().Package() == a.Descriptor().ParentFile().Package() {
			diffInto(paths, path+".", va.Message(), vb.Message())
			continue
		}
		if !va.Equal(vb) {
			*paths = append(*paths, path)
		}
	}
}
