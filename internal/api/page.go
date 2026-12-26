package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/ringmaster217/fractal/internal/api/apierr"
)

// The page sizes of spec section 2.5.
const (
	DefaultPageSize = 50
	MaxPageSize     = 1000
)

// PageSize turns a requested pageSize into the number of results to return.
func PageSize(requested int32) (int, error) {
	switch {
	case requested < 0:
		return 0, apierr.InvalidField("pageSize", "must not be negative")
	case requested == 0:
		return DefaultPageSize, nil
	}
	return min(int(requested), MaxPageSize), nil
}

type pageToken struct {
	Query  string          `json:"q"`
	Cursor json.RawMessage `json:"c"`
}

// Parameters that may change from one page to the next: they do not affect
// which results there are or their order.
var pageParams = []string{
	"pageSize", "page_size", "pageToken", "page_token",
	"fields", "view", "includeUserState", "include_user_state",
}

// queryFingerprint identifies the list a token belongs to.
func queryFingerprint(r *http.Request) string {
	query := r.URL.Query()
	for _, name := range pageParams {
		query.Del(name)
	}
	sum := sha256.Sum256([]byte(r.URL.EscapedPath() + "\x00" + query.Encode()))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// EncodePageToken makes the nextPageToken for the list r asks for. The cursor,
// which must be encodable as JSON, says where the next page starts.
//
// Tokens are not signed, so the cursor that comes back is input the client
// controls: pass its values to queries as parameters, and apply access control
// without regard to it.
func EncodePageToken(r *http.Request, cursor any) (string, error) {
	c, err := json.Marshal(cursor)
	if err != nil {
		return "", apierr.Internal(err)
	}
	token, err := json.Marshal(pageToken{Query: queryFingerprint(r), Cursor: c})
	if err != nil {
		return "", apierr.Internal(err)
	}
	return base64.RawURLEncoding.EncodeToString(token), nil
}

// DecodePageToken reads the request's pageToken into cursor, which an empty
// token leaves untouched. A token is only good for the path and parameters it
// was issued for. See EncodePageToken about trusting the cursor.
func DecodePageToken(r *http.Request, token string, cursor any) error {
	if token == "" {
		return nil
	}
	invalid := apierr.InvalidField("pageToken", "is not a token for this list")
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return invalid
	}
	var t pageToken
	if json.Unmarshal(data, &t) != nil || t.Query != queryFingerprint(r) || json.Unmarshal(t.Cursor, cursor) != nil {
		return invalid
	}
	return nil
}
