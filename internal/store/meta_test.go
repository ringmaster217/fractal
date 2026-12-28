package store_test

import (
	"database/sql"
	"testing"

	"github.com/ringmaster217/fractal/internal/store"
	"github.com/ringmaster217/fractal/internal/store/storetest"
)

func TestMeta(t *testing.T) {
	db := storetest.Open(t)
	ctx := t.Context()

	if id, ok, err := store.GetMeta(ctx, db.Reader(), store.MetaServerID); err != nil || !ok || id == "" {
		t.Errorf("server_id = %q, %v, %v", id, ok, err)
	}
	if _, ok, err := store.GetMeta(ctx, db.Reader(), "nothing"); err != nil || ok {
		t.Errorf("missing key: %v, %v", ok, err)
	}
	err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := store.SetMeta(ctx, tx, "k", "one"); err != nil {
			return err
		}
		if err := store.SetMeta(ctx, tx, "k", "two"); err != nil {
			return err
		}
		if err := store.InsertMetaIfAbsent(ctx, tx, "k", "three"); err != nil {
			return err
		}
		return store.InsertMetaIfAbsent(ctx, tx, "j", "first")
	})
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"k": "two", "j": "first"} {
		if got, _, err := store.GetMeta(ctx, db.Reader(), key); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", key, got, err, want)
		}
	}
}
