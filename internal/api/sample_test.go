package api_test

// A sample resource, built as a real endpoint would be, that exercises every
// shared helper. It uses the generated messages and only the exported API.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/ringmaster217/fractal/internal/api"
	"github.com/ringmaster217/fractal/internal/api/apierr"
	"github.com/ringmaster217/fractal/internal/api/codec"
	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// sample is an in-memory store of libraries and users. One lock stands for the
// transaction a real handler would use.
type sample struct {
	mu        sync.Mutex
	libraries map[string]*fractalv1.Library
	revision  map[string]int
	users     []*fractalv1.User
	replay    *api.ReplayCache
}

func (s *sample) etag(id string) string {
	s.revision[id]++
	return api.NewETag(id, fmt.Sprint(s.revision[id]))
}

// load returns a copy, so that a handler can still reject after changing it.
func (s *sample) load(id string) (*fractalv1.Library, error) {
	lib, ok := s.libraries[id]
	if !ok {
		return nil, apierr.NotFound("library %q not found", id)
	}
	return proto.CloneOf(lib), nil
}

func validateLibrary(lib *fractalv1.Library) error {
	switch {
	case lib.DisplayName == "":
		return apierr.InvalidField("displayName", "is required")
	case lib.ContentType == fractalv1.Library_CONTENT_TYPE_UNSPECIFIED:
		return apierr.InvalidField("contentType", "is required")
	case len(lib.Directories) == 0:
		return apierr.InvalidField("directories", "is required")
	}
	return nil
}

func (s *sample) create(_ *http.Request, req *fractalv1.CreateLibraryRequest) (*fractalv1.Library, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	lib := req.Library
	// The ID comes from ?id=, whatever the body says.
	lib.Id = req.Id
	if lib.Id == "" {
		lib.Id = fmt.Sprintf("lib%d", len(s.libraries)+1)
	}
	if err := validateLibrary(lib); err != nil {
		return nil, err
	}
	if _, ok := s.libraries[lib.Id]; ok {
		return nil, apierr.AlreadyExists("library %q already exists", lib.Id)
	}
	lib.ScanState = fractalv1.Library_IDLE
	lib.CreateTime = timestamppb.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC))
	if req.ValidateOnly {
		return lib, nil
	}
	lib.Etag = s.etag(lib.Id)
	s.libraries[lib.Id] = lib
	return lib, nil
}

func (s *sample) get(r *http.Request, req *fractalv1.GetLibraryRequest) (*fractalv1.Library, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	req.Id = r.PathValue("library")
	return s.load(req.Id)
}

type offset struct {
	Offset int `json:"o"`
}

func (s *sample) list(r *http.Request, req *fractalv1.ListLibrariesRequest) (*fractalv1.ListLibrariesResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	size, err := api.PageSize(req.PageSize)
	if err != nil {
		return nil, err
	}
	var at offset
	if err := api.DecodePageToken(r, req.PageToken, &at); err != nil {
		return nil, err
	}
	var matching []*fractalv1.Library
	for _, lib := range s.libraries {
		if strings.Contains(lib.DisplayName, req.Filter) {
			matching = append(matching, lib)
		}
	}
	slices.SortFunc(matching, func(a, b *fractalv1.Library) int { return strings.Compare(a.Id, b.Id) })

	// The cursor is the client's, so it is not trusted to be in range.
	start := min(max(at.Offset, 0), len(matching))
	end := min(start+size, len(matching))
	resp := &fractalv1.ListLibrariesResponse{Libraries: matching[start:end], TotalSize: proto.Int32(int32(len(matching)))}
	if end < len(matching) {
		if resp.NextPageToken, err = api.EncodePageToken(r, offset{end}); err != nil {
			return nil, err
		}
	}
	return proto.CloneOf(resp), nil
}

func (s *sample) update(r *http.Request, req *fractalv1.UpdateLibraryRequest) (*fractalv1.Library, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := r.PathValue("library")
	lib, err := s.load(id)
	if err != nil {
		return nil, err
	}
	if err := api.CheckETag(lib.Etag, req.Library.Etag); err != nil {
		return nil, err
	}
	if _, err := codec.ApplyUpdate(lib, req.Library, req.UpdateMask); err != nil {
		return nil, err
	}
	if err := validateLibrary(lib); err != nil {
		return nil, err
	}
	if req.ValidateOnly {
		return lib, nil
	}
	lib.Etag = s.etag(id)
	s.libraries[id] = lib
	return proto.CloneOf(lib), nil
}

func (s *sample) delete(r *http.Request, req *fractalv1.DeleteLibraryRequest) (*emptypb.Empty, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	req.Id = r.PathValue("library")
	lib, err := s.load(req.Id)
	if err != nil {
		return nil, err
	}
	if err := api.CheckETag(lib.Etag, req.Etag); err != nil {
		return nil, err
	}
	if !req.ValidateOnly {
		delete(s.libraries, req.Id)
	}
	return &emptypb.Empty{}, nil
}

func (s *sample) scan(r *http.Request, req *fractalv1.ScanLibraryRequest) (*fractalv1.Operation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	req.Id = r.PathValue("library")
	if _, err := s.load(req.Id); err != nil {
		return nil, err
	}
	metadata, err := anypb.New(&fractalv1.ScanLibraryMetadata{LibraryId: req.Id})
	if err != nil {
		return nil, err
	}
	return &fractalv1.Operation{Id: "op_1", Metadata: metadata}, nil
}

func (s *sample) createUser(r *http.Request, req *fractalv1.CreateUserRequest) (*fractalv1.User, error) {
	// The scope is the caller's ID; the sample has no sign-in.
	return api.Replay(r.Context(), s.replay, "u_admin", req, func() (*fractalv1.User, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		user := req.User
		if user.Username == "" || user.Password == "" {
			return nil, apierr.InvalidArgument("username and password are required")
		}
		user.Id = fmt.Sprintf("u_%d", len(s.users)+1)
		s.users = append(s.users, proto.CloneOf(user))
		return user, nil
	})
}

func files(w http.ResponseWriter, r *http.Request) error {
	path := r.PathValue("path")
	if slices.Contains(strings.Split(path, "/"), "..") {
		return apierr.Status(http.StatusForbidden)
	}
	if path != "seg-00001.m4s" {
		return apierr.NotFound("no file %q", path)
	}
	_, err := io.WriteString(w, "bytes")
	return err
}

type client struct {
	t      *testing.T
	sample *sample
	url    string
	http   *http.Client
}

type response struct {
	status int
	header http.Header
	body   string
}

func newSample(t *testing.T) *client {
	t.Helper()
	s := &sample{
		libraries: map[string]*fractalv1.Library{},
		revision:  map[string]int{},
		replay:    api.NewReplayCache(12*time.Hour, 10000),
	}
	rt := api.NewRouter()
	rt.Handle("POST", "/v1/libraries", api.Unary("library", s.create))
	rt.Handle("GET", "/v1/libraries", api.Unary(api.NoBody, s.list))
	rt.Handle("GET", "/v1/libraries/{library}", api.Unary(api.NoBody, s.get))
	rt.Handle("PATCH", "/v1/libraries/{library}", api.Unary("library", s.update))
	rt.Handle("DELETE", "/v1/libraries/{library}", api.Unary(api.NoBody, s.delete))
	rt.Handle("POST", "/v1/libraries/{library}:scan", api.Unary(api.WholeBody, s.scan))
	rt.Handle("POST", "/v1/users", api.Unary("user", s.createUser))
	rt.Handle("GET", "/v1/libraries/{library}/files/{path=**}", files, api.Bare())

	srv := httptest.NewServer(api.Root(api.Options{Log: slog.New(slog.DiscardHandler)}, rt))
	t.Cleanup(srv.Close)
	return &client{t: t, sample: s, url: srv.URL, http: srv.Client()}
}

func (c *client) send(method, target string, body io.Reader) response {
	c.t.Helper()
	req, err := http.NewRequestWithContext(c.t.Context(), method, c.url+target, body)
	if err != nil {
		c.t.Fatal(err)
	}
	res, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return response{res.StatusCode, res.Header, string(data)}
}

func (c *client) do(method, target, body string) response {
	c.t.Helper()
	return c.send(method, target, strings.NewReader(body))
}

// ok expects a 200 and decodes the response.
func (c *client) ok(method, target, body string, into proto.Message) response {
	c.t.Helper()
	res := c.do(method, target, body)
	if res.status != http.StatusOK {
		c.t.Fatalf("%s %s: %d %s", method, target, res.status, res.body)
	}
	if err := codec.Unmarshal([]byte(res.body), into); err != nil {
		c.t.Fatalf("%s %s: %v: %s", method, target, err, res.body)
	}
	return res
}

// fails expects an error envelope with the given status.
func (c *client) fails(res response, status int, code, message string) {
	c.t.Helper()
	var got struct {
		Error struct {
			Code            int
			Status, Message string
		}
	}
	if err := json.Unmarshal([]byte(res.body), &got); err != nil {
		c.t.Fatalf("not an envelope: %d %q", res.status, res.body)
	}
	if res.status != status || got.Error.Code != status || got.Error.Status != code ||
		!strings.Contains(got.Error.Message, message) {
		c.t.Errorf("got %d %s, want %d %s containing %q", res.status, res.body, status, code, message)
	}
	if h := res.header; h.Get("Content-Type") != "application/json; charset=utf-8" || h.Get("Cache-Control") != "no-store" {
		c.t.Errorf("error headers: %v", h)
	}
}

const newLibrary = `{"displayName":"Movies","contentType":"MOVIES","directories":["/media/movies"]}`

func (c *client) createLibrary(id, name string) *fractalv1.Library {
	c.t.Helper()
	lib := &fractalv1.Library{}
	c.ok("POST", "/v1/libraries?id="+id, strings.Replace(newLibrary, "Movies", name, 1), lib)
	return lib
}

func (c *client) getLibrary(id string) *fractalv1.Library {
	c.t.Helper()
	lib := &fractalv1.Library{}
	c.ok("GET", "/v1/libraries/"+id, "", lib)
	return lib
}

func TestSampleCreate(t *testing.T) {
	c := newSample(t)

	// validateOnly returns what would be made and persists nothing.
	dry := &fractalv1.Library{}
	c.ok("POST", "/v1/libraries?id=movies&validateOnly=true", newLibrary, dry)
	if dry.Id != "movies" || dry.Etag != "" || len(c.sample.libraries) != 0 {
		t.Errorf("validateOnly: %v, %d stored", dry, len(c.sample.libraries))
	}
	// And it validates.
	c.fails(c.do("POST", "/v1/libraries?validateOnly=true", `{}`), 400, "INVALID_ARGUMENT", "displayName: is required")

	// Output-only fields in the body are ignored, as is an id that is not ?id=.
	lib := &fractalv1.Library{}
	res := c.ok("POST", "/v1/libraries?id=movies", `{"id":"sneaky","displayName":"Movies","contentType":"MOVIES",
		"directories":["/m"],"itemCount":99,"scanState":"SCANNING","lastScanOperationId":"op_x"}`, lib)
	if lib.Id != "movies" || lib.ItemCount != 0 || lib.ScanState != fractalv1.Library_IDLE || lib.LastScanOperationId != "" || lib.Etag == "" {
		t.Errorf("created %v", lib)
	}
	// Defaults are written.
	for _, want := range []string{`"enabled":false`, `"itemCount":0`, `"metadataLanguage":""`} {
		if !strings.Contains(res.body, want) {
			t.Errorf("no %s in %s", want, res.body)
		}
	}
	if h := res.header; h.Get("Content-Type") != "application/json; charset=utf-8" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("headers: %v", h)
	}
	c.fails(c.do("POST", "/v1/libraries?id=movies", newLibrary), 409, "ALREADY_EXISTS", "movies")
}

func TestSampleFields(t *testing.T) {
	c := newSample(t)
	c.createLibrary("movies", "Movies")
	if res := c.do("GET", "/v1/libraries/movies?fields=id,displayName", ""); res.body != `{"displayName":"Movies","id":"movies"}` {
		t.Errorf("fields: %d %s", res.status, res.body)
	}
	c.fails(c.do("GET", "/v1/libraries/movies?fields=nope", ""), 400, "INVALID_ARGUMENT", "fields:")
	// A bad "fields" is refused before anything changes.
	c.fails(c.do("PATCH", "/v1/libraries/movies?updateMask=displayName&fields=nope", `{"displayName":"x"}`), 400, "INVALID_ARGUMENT", "fields:")
	if got := c.getLibrary("movies").DisplayName; got != "Movies" {
		t.Errorf("displayName = %q", got)
	}
}

func TestSampleUpdate(t *testing.T) {
	c := newSample(t)
	first := c.createLibrary("movies", "Movies")
	const path = "/v1/libraries/movies"

	// A missing updateMask is INVALID_ARGUMENT, with the field named.
	res := c.do("PATCH", path, `{"displayName":"x"}`)
	c.fails(res, 400, "INVALID_ARGUMENT", "updateMask: is required")
	want := `"details":[{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"updateMask","description":"is required"}]}]`
	if !strings.Contains(res.body, want) {
		t.Errorf("details: %s", res.body)
	}
	for _, mask := range []string{"", "*", "nope"} {
		c.fails(c.do("PATCH", path+"?updateMask="+mask, `{}`), 400, "INVALID_ARGUMENT", "updateMask:")
	}

	// Only masked fields change, and output-only ones never do.
	got := &fractalv1.Library{}
	c.ok("PATCH", path+"?updateMask=enabled,itemCount,id", `{"id":"other","enabled":true,"displayName":"no","itemCount":9}`, got)
	if !got.Enabled || got.DisplayName != "Movies" || got.ItemCount != 0 || got.Id != "movies" {
		t.Errorf("patched %v", got)
	}
	if got.Etag == first.Etag {
		t.Error("etag did not change")
	}

	// A stale etag is ABORTED; the current one and none at all are accepted.
	c.fails(c.do("PATCH", path+"?updateMask=displayName", `{"displayName":"x","etag":"`+first.Etag+`"}`), 409, "ABORTED", "etag")
	c.ok("PATCH", path+"?updateMask=displayName", `{"displayName":"second","etag":"`+got.Etag+`"}`, got)
	c.ok("PATCH", path+"?updateMask=displayName", `{"displayName":"third"}`, got)
	if got.DisplayName != "third" {
		t.Errorf("displayName = %q", got.DisplayName)
	}

	// content_type is immutable.
	c.fails(c.do("PATCH", path+"?updateMask=contentType", `{"contentType":"TV_SHOWS"}`), 400, "INVALID_ARGUMENT", "contentType: cannot be changed")
	// REQUIRED is checked on the result.
	c.fails(c.do("PATCH", path+"?updateMask=directories", `{}`), 400, "INVALID_ARGUMENT", "directories")

	// validateOnly returns the result without saving it.
	c.ok("PATCH", path+"?updateMask=displayName&validateOnly=true", `{"displayName":"dry"}`, got)
	if got.DisplayName != "dry" || c.getLibrary("movies").DisplayName != "third" {
		t.Errorf("validateOnly: %v, stored %v", got, c.getLibrary("movies"))
	}

	c.fails(c.do("PATCH", "/v1/libraries/nope?updateMask=enabled", `{}`), 404, "NOT_FOUND", `"nope"`)
}

func TestSampleUnknownInput(t *testing.T) {
	c := newSample(t)
	c.createLibrary("movies", "Movies")
	const path = "/v1/libraries/movies"
	c.fails(c.do("PATCH", path+"?updateMask=enabled", `{"enabld":true}`), 400, "INVALID_ARGUMENT", "enabld")
	// A misspelt validateOnly must not turn a dry run into a real one.
	c.fails(c.do("DELETE", path+"?validateonly=true", ""), 400, "INVALID_ARGUMENT", "validateonly: unknown query parameter")
	c.fails(c.do("DELETE", path+"?validateOnly=yes", ""), 400, "INVALID_ARGUMENT", "validateOnly: invalid value")
	c.fails(c.do("DELETE", path+"?validateOnly=true;x", ""), 400, "INVALID_ARGUMENT", "malformed query")
	c.fails(c.do("GET", path+"?validateOnly=true", ""), 400, "INVALID_ARGUMENT", "unknown query parameter")
	c.fails(c.do("GET", "/v1/libraries?filter=%ff", ""), 400, "INVALID_ARGUMENT", "not valid UTF-8")
	c.getLibrary("movies")
	// Content-Type is not checked: strings.Reader sends none, curl -d a form.
	req, err := http.NewRequestWithContext(t.Context(), "PATCH", c.url+path+"?updateMask=enabled", strings.NewReader(`{"enabled":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || !c.getLibrary("movies").Enabled {
		t.Errorf("form content type: %d", res.StatusCode)
	}
}

func TestSamplePaging(t *testing.T) {
	c := newSample(t)
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		c.createLibrary(id, "Movies")
	}
	var seen []string
	token, first := "", ""
	for range 10 {
		page := &fractalv1.ListLibrariesResponse{}
		c.ok("GET", "/v1/libraries?filter=Mov&pageSize=2&pageToken="+token, "", page)
		for _, lib := range page.Libraries {
			seen = append(seen, lib.Id)
		}
		if page.GetTotalSize() != 5 {
			t.Errorf("totalSize = %d", page.GetTotalSize())
		}
		if token = page.NextPageToken; token == "" {
			break
		}
		if first == "" {
			first = token
		}
	}
	if strings.Join(seen, "") != "abcde" {
		t.Errorf("seen %q", seen)
	}
	// The page size may change between pages, the filter may not.
	c.ok("GET", "/v1/libraries?filter=Mov&pageSize=5&pageToken="+first, "", &fractalv1.ListLibrariesResponse{})
	for _, target := range []string{
		"/v1/libraries?filter=Other&pageToken=" + first,
		"/v1/libraries?pageToken=" + first,
		"/v1/libraries?filter=Mov&pageToken=garbage!",
		"/v1/libraries?filter=Mov&pageToken=" + first[:len(first)-3],
	} {
		c.fails(c.do("GET", target, ""), 400, "INVALID_ARGUMENT", "pageToken:")
	}
	c.fails(c.do("GET", "/v1/libraries?pageSize=-1", ""), 400, "INVALID_ARGUMENT", "pageSize:")
	c.fails(c.do("GET", "/v1/libraries?pageSize=two", ""), 400, "INVALID_ARGUMENT", "pageSize:")
}

func TestSampleDeleteAndScan(t *testing.T) {
	c := newSample(t)
	lib := c.createLibrary("movies", "Movies")
	const path = "/v1/libraries/movies"

	res := c.do("POST", path+":scan", "")
	if res.status != 200 || !strings.Contains(res.body, `"@type":"type.googleapis.com/fractal.v1.ScanLibraryMetadata"`) ||
		!strings.Contains(res.body, `"libraryId":"movies"`) || !strings.Contains(res.body, `"done":false`) {
		t.Errorf("scan: %d %s", res.status, res.body)
	}
	c.ok("POST", path+":scan", `{"id":"ignored"}`, &fractalv1.Operation{})

	c.fails(c.do("DELETE", path+"?etag=stale", ""), 409, "ABORTED", "etag")
	c.getLibrary("movies")
	c.ok("DELETE", path+"?etag="+lib.Etag+"&validateOnly=true", "", &emptypb.Empty{})
	c.getLibrary("movies")
	if res := c.ok("DELETE", path+"?etag="+lib.Etag, "", &emptypb.Empty{}); res.body != "{}" {
		t.Errorf("delete: %q", res.body)
	}
	c.fails(c.do("GET", path, ""), 404, "NOT_FOUND", "movies")

	c.createLibrary("movies", "Movies")
	c.ok("DELETE", path, "", &emptypb.Empty{}) // no etag
}

func TestSampleRequestID(t *testing.T) {
	c := newSample(t)
	const target = "/v1/users?requestId=1b4e28ba-2fa1-11d2-883f-0016d3cca427"
	const body = `{"username":"ann","password":"hunter2hunter2"}`
	one := c.do("POST", target, body)
	two := c.do("POST", target, body)
	// The case of the ID does not matter.
	upper := c.do("POST", "/v1/users?requestId=1B4E28BA-2FA1-11D2-883F-0016D3CCA427", body)
	for _, res := range []response{one, two, upper} {
		if res.status != 200 || res.body != one.body {
			t.Errorf("replay: %d %s, first %s", res.status, res.body, one.body)
		}
		if strings.Contains(res.body, "hunter2") || strings.Contains(res.body, `"password":`) {
			t.Errorf("password in response: %s", res.body)
		}
	}
	if len(c.sample.users) != 1 {
		t.Fatalf("%d users", len(c.sample.users))
	}
	c.fails(c.do("POST", target, `{"username":"bob","password":"hunter2hunter2"}`), 400, "INVALID_ARGUMENT", "requestId:")
	c.fails(c.do("POST", "/v1/users?requestId=42", body), 400, "INVALID_ARGUMENT", "requestId: must be a UUID")
	if res := c.do("POST", "/v1/users", body); res.status != 200 || res.body == one.body || len(c.sample.users) != 2 {
		t.Errorf("without requestId: %d %s", res.status, res.body)
	}
}

func TestSampleBareRoute(t *testing.T) {
	c := newSample(t)
	const files = "/v1/libraries/movies/files/"
	if res := c.do("GET", files+"seg-00001.m4s", ""); res.status != 200 || res.body != "bytes" {
		t.Errorf("GET: %d %q", res.status, res.body)
	}
	for target, status := range map[string]int{
		files + "nope":            404,
		files:                     404,
		files + "../secret":       403,
		files + "a/%2e%2e/secret": 403,
		files + "a%2F..%2Fsecret": 403,
	} {
		res := c.do("GET", target, "")
		if res.status != status || res.body != "" || res.header.Get("Content-Type") != "" ||
			res.header.Get("Cache-Control") != "no-store" || res.header.Get("Content-Length") != "0" {
			t.Errorf("%s: %d %q %v", target, res.status, res.body, res.header)
		}
	}
	res := c.do("DELETE", files+"nope", "")
	if res.status != 405 || res.body != "" || res.header.Get("Allow") != "GET, HEAD" {
		t.Errorf("405: %d %q %v", res.status, res.body, res.header)
	}
}

func TestSampleTransportErrors(t *testing.T) {
	c := newSample(t)
	big := `{"displayName":"` + strings.Repeat("x", api.DefaultMaxBody) + `"}`
	c.fails(c.do("POST", "/v1/libraries", big), 413, "INVALID_ARGUMENT", "larger than")
	// Without a Content-Length the limit is found while reading.
	c.fails(c.send("POST", "/v1/libraries", io.MultiReader(bytes.NewReader([]byte(big)))), 413, "INVALID_ARGUMENT", "larger than")

	res := c.do("PUT", "/v1/libraries/movies", newLibrary)
	c.fails(res, 405, "UNIMPLEMENTED", "method not allowed")
	if got := res.header.Get("Allow"); got != "DELETE, GET, HEAD, PATCH" {
		t.Errorf("Allow = %q", got)
	}
	c.fails(c.do("GET", "/v1/nothing", ""), 404, "NOT_FOUND", "no such method")
	c.fails(c.do("GET", "/v1:search", ""), 404, "NOT_FOUND", "no such method")
}
