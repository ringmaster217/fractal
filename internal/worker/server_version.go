package worker

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	fractalv1 "github.com/ringmaster217/fractal/internal/gen/fractal/v1"
)

// ServerVersion asks the server at base which version it runs. It needs no
// token, so it answers even a worker that the server will no longer register.
func ServerVersion(ctx context.Context, base string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/v1/serverInfo", nil)
	if err != nil {
		return "", err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("asking the server its version: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asking the server its version: %w", answerError(res))
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return "", fmt.Errorf("asking the server its version: %w", err)
	}
	info := &fractalv1.ServerInfo{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(data, info); err != nil {
		return "", fmt.Errorf("asking the server its version: %w", err)
	}
	return info.Version, nil
}
