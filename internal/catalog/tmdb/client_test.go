package tmdb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const key = "0123456789abcdef"

func TestRetries(t *testing.T) {
	var calls int
	var waits []time.Duration
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls++; calls < 3 {
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = w.Write([]byte(`{"id":1,"title":"Heat"}`))
	}))
	defer srv.Close()
	c := &Client{
		Key: func() string { return key }, BaseURL: srv.URL, Interval: time.Nanosecond,
		Sleep: func(_ context.Context, d time.Duration) error { waits = append(waits, d); return nil },
	}
	m, err := c.Movie(t.Context(), "en-US", 1)
	if err != nil || m.Title != "Heat" || len(waits) != 2 || waits[0] != 7*time.Second {
		t.Errorf("%+v %v, waited %v", m, err, waits)
	}
}

func TestInterval(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()
	c := &Client{Key: func() string { return key }, BaseURL: srv.URL, Interval: 30 * time.Millisecond}
	start := time.Now()
	for range 4 {
		if _, err := c.Person(t.Context(), "", 1); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(start); took < 90*time.Millisecond {
		t.Errorf("4 requests in %v", took)
	}
}

func TestErrorsHideTheKey(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens
	c := &Client{
		Key: func() string { return key }, BaseURL: srv.URL, Interval: time.Nanosecond,
		Sleep: func(context.Context, time.Duration) error { return nil },
	}
	_, err := c.SearchMovies(t.Context(), "", "Heat", 0)
	if err == nil || strings.Contains(err.Error(), key) {
		t.Errorf("err = %v", err)
	}
	c.Key = func() string { return "" }
	if _, err := c.Movie(t.Context(), "", 1); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("no key: %v", err)
	}
}
