package codec_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// nodeDescriptor describes a recursive test-only message with every kind of
// nesting:
//
//	message Node {
//	  string out_value = 1 [OUTPUT_ONLY];
//	  string in_value = 2 [INPUT_ONLY];
//	  string etag = 3 [OUTPUT_ONLY];
//	  Node child = 4;
//	  repeated Node children = 5;
//	  map<string, Node> named = 6;
//	}
func nodeDescriptor(t *testing.T) protoreflect.MessageDescriptor {
	t.Helper()
	behavior := func(b annotations.FieldBehavior) *descriptorpb.FieldOptions {
		o := &descriptorpb.FieldOptions{}
		proto.SetExtension(o, annotations.E_FieldBehavior, []annotations.FieldBehavior{b})
		return o
	}
	field := func(name string, number int32, repeated bool, typeName string, o *descriptorpb.FieldOptions) *descriptorpb.FieldDescriptorProto {
		f := &descriptorpb.FieldDescriptorProto{
			Name:    proto.String(name),
			Number:  proto.Int32(number),
			Type:    descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum(),
			Label:   descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Options: o,
		}
		if repeated {
			f.Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
		}
		if typeName != "" {
			f.Type = descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum()
			f.TypeName = proto.String(typeName)
		}
		return f
	}
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name:       proto.String("apitest/node.proto"),
		Package:    proto.String("apitest"),
		Syntax:     proto.String("proto3"),
		Dependency: []string{"google/api/field_behavior.proto"},
		MessageType: []*descriptorpb.DescriptorProto{{
			Name: proto.String("Node"),
			Field: []*descriptorpb.FieldDescriptorProto{
				field("out_value", 1, false, "", behavior(annotations.FieldBehavior_OUTPUT_ONLY)),
				field("in_value", 2, false, "", behavior(annotations.FieldBehavior_INPUT_ONLY)),
				field("etag", 3, false, "", behavior(annotations.FieldBehavior_OUTPUT_ONLY)),
				field("child", 4, false, ".apitest.Node", nil),
				field("children", 5, true, ".apitest.Node", nil),
				field("named", 6, true, ".apitest.Node.NamedEntry", nil),
			},
			NestedType: []*descriptorpb.DescriptorProto{{
				Name:    proto.String("NamedEntry"),
				Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
				Field: []*descriptorpb.FieldDescriptorProto{
					field("key", 1, false, "", nil),
					field("value", 2, false, ".apitest.Node", nil),
				},
			}},
		}},
	}, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	return file.Messages().ByName("Node")
}

const fullNode = `{"outValue":"O","inValue":"I","etag":"E",
	"child":{"outValue":"O","inValue":"I","etag":"E"},
	"children":[{"outValue":"O","inValue":"I","etag":"E"}],
	"named":{"k":{"outValue":"O","inValue":"I","etag":"E"}}}`

func node(t *testing.T) *dynamicpb.Message {
	t.Helper()
	n := dynamicpb.NewMessage(nodeDescriptor(t))
	if err := codec.Unmarshal([]byte(fullNode), n); err != nil {
		t.Fatal(err)
	}
	return n
}

func marshal(t *testing.T, msg proto.Message, fields string) string {
	t.Helper()
	sel, err := codec.ParseFields(msg.ProtoReflect().Descriptor(), fields)
	if err != nil {
		t.Fatal(err)
	}
	out, err := codec.Marshal(msg, sel)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestMarshalRemovesInputOnlyAtEveryDepth(t *testing.T) {
	n := node(t)
	before := proto.Clone(n)
	out := marshal(t, n, "")
	if strings.Contains(out, "inValue") {
		t.Errorf("INPUT_ONLY written: %s", out)
	}
	if got := strings.Count(out, `"outValue":"O"`); got != 4 {
		t.Errorf("%d outValues, want 4: %s", got, out)
	}
	if !proto.Equal(before, n) {
		t.Error("Marshal changed the message")
	}
}

func TestClearOutputOnlyAtEveryDepthKeepsEtag(t *testing.T) {
	n := node(t)
	codec.ClearOutputOnly(n)
	out, err := protojson.Marshal(n)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if strings.Contains(s, "outValue") || strings.Count(s, "etag") != 4 || strings.Count(s, "inValue") != 4 {
		t.Errorf("got %s", s)
	}
}

func TestMarshalDefaultsAndEncoding(t *testing.T) {
	out := marshal(t, &fractalv1.User{Username: "<&>"}, "")
	for _, want := range []string{`"username":"<&>"`, `"enabled":false`, `"libraryIds":[]`, `"role":"`} {
		if !strings.Contains(out, want) {
			t.Errorf("no %s in %s", want, out)
		}
	}
	// Cleared fields would still be emitted, so they must be removed.
	if strings.Contains(out, "password\"") {
		t.Errorf("password written: %s", out)
	}
	if out := marshal(t, &fractalv1.Image{SizeBytes: 5}, ""); !strings.Contains(out, `"sizeBytes":"5"`) {
		t.Errorf("int64 is not a string: %s", out)
	}
	settings := marshal(t, &fractalv1.Settings{TmdbApiKey: "SECRET", TmdbApiKeySet: true}, "")
	if strings.Contains(settings, "SECRET") || strings.Contains(settings, `"tmdbApiKey":`) || !strings.Contains(settings, `"tmdbApiKeySet":true`) {
		t.Errorf("settings: %s", settings)
	}
}

func TestMarshalAny(t *testing.T) {
	pack := func(m proto.Message) *anypb.Any {
		a, err := anypb.New(m)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	user := &fractalv1.User{Username: "x", Password: "SECRET"}
	for name, op := range map[string]*fractalv1.Operation{
		"metadata":  {Metadata: pack(user)},
		"response":  {Result: &fractalv1.Operation_Response{Response: pack(user)}},
		"any inAny": {Metadata: pack(pack(user))},
	} {
		if out := marshal(t, op, ""); strings.Contains(out, "SECRET") || !strings.Contains(out, `"username":"x"`) {
			t.Errorf("%s: %s", name, out)
		}
	}
	out := marshal(t, &fractalv1.Operation{Metadata: pack(durationpb.New(5e9))}, "")
	if !strings.Contains(out, `"value":"5s"`) {
		t.Errorf("well-known type in Any: %s", out)
	}
}

func TestFields(t *testing.T) {
	resp := &fractalv1.ListMoviesResponse{
		NextPageToken: "t",
		Movies: []*fractalv1.Movie{{
			Id: "m_1", Title: "T",
			UserState: &fractalv1.WatchState{Id: "m_1", Position: durationpb.New(5e9)},
		}},
	}
	for fields, want := range map[string]string{
		"nextPageToken":                     `{"nextPageToken":"t"}`,
		"next_page_token":                   `{"nextPageToken":"t"}`,
		"movies.id":                         `{"movies":[{"id":"m_1"}]}`,
		"movies.id, movies.title":           `{"movies":[{"id":"m_1","title":"T"}]}`,
		"movies.userState.position":         `{"movies":[{"userState":{"position":"5s"}}]}`,
		"movies.user_state.id,movies.id":    `{"movies":[{"id":"m_1","userState":{"id":"m_1"}}]}`,
		"movies.id,movies.id,nextPageToken": `{"movies":[{"id":"m_1"}],"nextPageToken":"t"}`,
	} {
		if got := marshal(t, resp, fields); got != want {
			t.Errorf("fields=%s: %s, want %s", fields, got, want)
		}
	}
	// A whole field, named before or after one of its subfields, stays whole.
	for _, fields := range []string{"movies,movies.id", "movies.id,movies"} {
		if got := marshal(t, resp, fields); !strings.Contains(got, `"title":"T"`) {
			t.Errorf("fields=%s: %s", fields, got)
		}
	}
	for _, fields := range []string{"", "*"} {
		if got := marshal(t, resp, fields); !strings.Contains(got, "nextPageToken") || !strings.Contains(got, "title") {
			t.Errorf("fields=%q: %s", fields, got)
		}
	}
	for _, fields := range []string{"nope", "movies.nope", "nextPageToken.x", "movies.userState.position.seconds", "movies,", "movies(id)"} {
		_, err := codec.ParseFields(resp.ProtoReflect().Descriptor(), fields)
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != code.Code_INVALID_ARGUMENT || !strings.HasPrefix(e.Message, "fields:") {
			t.Errorf("fields=%s: %v", fields, err)
		}
	}
}

func TestUnmarshalIsStrict(t *testing.T) {
	for _, in := range []string{
		`{"unknown":1}`, `{"role":"BOGUS"}`, `{"username":5}`, `{"createTime":"yesterday"}`,
		`{"username":"a","username":"b"}`, `null`, `[]`, `{} {}`, `{`, "{\"username\":\"\xff\"}", `   `,
	} {
		err := codec.Unmarshal([]byte(in), &fractalv1.User{})
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != code.Code_INVALID_ARGUMENT {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if !utf8.ValidString(e.Message) || !strings.HasPrefix(e.Message, "invalid request body: ") || strings.Contains(e.Message, "proto:") {
			t.Errorf("%q: message %q", in, e.Message)
		}
	}
}

func mask(paths ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: paths} }

func library() *fractalv1.Library {
	return &fractalv1.Library{
		Id: "movies", DisplayName: "Movies", ContentType: fractalv1.Library_MOVIES,
		Directories: []string{"/a"}, Enabled: true, ItemCount: 7, Etag: "e1",
	}
}

func TestApplyUpdate(t *testing.T) {
	tests := []struct {
		name    string
		src     *fractalv1.Library
		mask    []string
		applied []string
		change  func(*fractalv1.Library) // what differs afterwards
	}{
		{
			name: "one field", src: &fractalv1.Library{DisplayName: "new", Enabled: false},
			mask: []string{"displayName"}, applied: []string{"display_name"},
			change: func(l *fractalv1.Library) { l.DisplayName = "new" },
		},
		{
			name: "proto name, named twice", src: &fractalv1.Library{DisplayName: "new"},
			mask: []string{"display_name", "enabled", "displayName"}, applied: []string{"display_name", "enabled"},
			change: func(l *fractalv1.Library) { l.DisplayName, l.Enabled = "new", false },
		},
		{
			name: "list replaced", src: &fractalv1.Library{Directories: []string{"/b", "/c"}},
			mask: []string{"directories"}, applied: []string{"directories"},
			change: func(l *fractalv1.Library) { l.Directories = []string{"/b", "/c"} },
		},
		{
			name: "absent resets", src: &fractalv1.Library{},
			mask: []string{"directories"}, applied: []string{"directories"},
			change: func(l *fractalv1.Library) { l.Directories = nil },
		},
		{
			name: "read-only paths ignored", src: &fractalv1.Library{Id: "other", ItemCount: 99, Etag: "zz"},
			mask: []string{"id", "etag", "itemCount", "scanState", "lastScanTime.seconds"},
		},
		{
			name: "unchanged immutable ignored", src: &fractalv1.Library{ContentType: fractalv1.Library_MOVIES},
			mask: []string{"contentType"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dst, want := library(), library()
			if tt.change != nil {
				tt.change(want)
			}
			src := proto.Clone(tt.src)
			// lastScanTime.seconds is inside a well-known type, so unknown.
			paths := slices.DeleteFunc(slices.Clone(tt.mask), func(p string) bool { return p == "lastScanTime.seconds" })
			applied, err := codec.ApplyUpdate(dst, tt.src, mask(paths...))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(applied, tt.applied) {
				t.Errorf("applied = %q, want %q", applied, tt.applied)
			}
			if !proto.Equal(dst, want) {
				t.Errorf("got  %v\nwant %v", dst, want)
			}
			if !proto.Equal(src, tt.src) {
				t.Error("src changed")
			}
		})
	}
}

func TestApplyUpdateErrors(t *testing.T) {
	src := &fractalv1.Library{DisplayName: "new", ContentType: fractalv1.Library_TV_SHOWS}
	for name, tt := range map[string]struct {
		mask  *fieldmaskpb.FieldMask
		field string
	}{
		"nil mask":            {nil, "updateMask"},
		"empty mask":          {mask(), "updateMask"},
		"star":                {mask("*"), "updateMask"},
		"unknown":             {mask("displayName", "nope"), "updateMask"},
		"into a list":         {mask("directories.x"), "updateMask"},
		"into a scalar":       {mask("displayName.x"), "updateMask"},
		"into well-known":     {mask("lastScanTime.seconds"), "updateMask"},
		"empty path":          {mask(""), "updateMask"},
		"immutable":           {mask("displayName", "contentType"), "contentType"},
		"immutable is absent": {mask("content_type"), "content_type"},
	} {
		dst, from := library(), src
		if name == "immutable is absent" {
			from = &fractalv1.Library{}
		}
		_, err := codec.ApplyUpdate(dst, from, tt.mask)
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != code.Code_INVALID_ARGUMENT || !strings.HasPrefix(e.Message, tt.field+":") {
			t.Errorf("%s: %v", name, err)
		}
		if !proto.Equal(dst, library()) {
			t.Errorf("%s: dst changed: %v", name, dst)
		}
	}
}

func TestApplyUpdateNested(t *testing.T) {
	dst := &fractalv1.Settings{ServerName: "s", Transcoding: &fractalv1.TranscodingSettings{
		HardwareAcceleration: &fractalv1.HardwareAccelerationSettings{AllowSoftwareFallback: true},
	}}
	src := &fractalv1.Settings{Transcoding: &fractalv1.TranscodingSettings{
		HardwareAcceleration: &fractalv1.HardwareAccelerationSettings{Mode: fractalv1.HardwareAccelerationSettings_REQUIRED},
	}}
	applied, err := codec.ApplyUpdate(dst, src, mask("transcoding.hardwareAcceleration.mode"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(applied, []string{"transcoding.hardware_acceleration.mode"}) {
		t.Errorf("applied = %q", applied)
	}
	hw := dst.Transcoding.HardwareAcceleration
	if hw.Mode != fractalv1.HardwareAccelerationSettings_REQUIRED || !hw.AllowSoftwareFallback || dst.ServerName != "s" {
		t.Errorf("got %v", dst)
	}

	// Clearing inside a parent that neither side has creates nothing.
	empty := &fractalv1.Settings{}
	if _, err := codec.ApplyUpdate(empty, &fractalv1.Settings{}, mask("transcription.model")); err != nil {
		t.Fatal(err)
	}
	if empty.Transcription != nil {
		t.Errorf("created %v", empty.Transcription)
	}

	// An INPUT_ONLY field can be written.
	if _, err := codec.ApplyUpdate(empty, &fractalv1.Settings{TmdbApiKey: "k"}, mask("tmdbApiKey")); err != nil || empty.TmdbApiKey != "k" {
		t.Errorf("tmdbApiKey = %q, %v", empty.TmdbApiKey, err)
	}
}

func TestApplyUpdateKeepsOutputOnlyInReplacedMessage(t *testing.T) {
	old := func() *fractalv1.Person {
		return &fractalv1.Person{ProfileImage: &fractalv1.Image{Id: "img_old", Blurhash: "b", SourceUri: "u", SizeBytes: 3}}
	}
	dst := old()
	if _, err := codec.ApplyUpdate(dst, &fractalv1.Person{ProfileImage: &fractalv1.Image{Id: "img_new"}}, mask("profileImage")); err != nil {
		t.Fatal(err)
	}
	want := &fractalv1.Image{Id: "img_new", SourceUri: "u", SizeBytes: 3}
	if !proto.Equal(dst.ProfileImage, want) {
		t.Errorf("replaced: %v", dst.ProfileImage)
	}

	dst = old()
	if _, err := codec.ApplyUpdate(dst, &fractalv1.Person{}, mask("profileImage")); err != nil {
		t.Fatal(err)
	}
	want = &fractalv1.Image{SourceUri: "u", SizeBytes: 3}
	if !proto.Equal(dst.ProfileImage, want) {
		t.Errorf("cleared: %v", dst.ProfileImage)
	}

	dst = &fractalv1.Person{ProfileImage: &fractalv1.Image{Id: "img_old"}}
	if _, err := codec.ApplyUpdate(dst, &fractalv1.Person{}, mask("profileImage")); err != nil {
		t.Fatal(err)
	}
	if dst.ProfileImage != nil {
		t.Errorf("not cleared: %v", dst.ProfileImage)
	}
}
