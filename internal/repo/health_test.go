package repo_test

import (
	"context"
	"path/filepath"
	"testing"

	"attendancething/internal/db"
	"attendancething/internal/migrate"
	"attendancething/internal/repo"
)

func TestPingAndSchemaVersion(t *testing.T) {
	store, _ := newStore(t) // migrated by newStore
	if err := store.Ping(context.Background()); err != nil {
		t.Fatalf("Ping migrated: %v", err)
	}
	migs, err := migrate.DefaultMigrations()
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.SchemaVersion(context.Background())
	if err != nil || v != migs[len(migs)-1].Version {
		t.Fatalf("SchemaVersion = %d err=%v, want %d", v, err, migs[len(migs)-1].Version)
	}

	// Nil pool: clean errors, no panic.
	nilStore := repo.New(nil)
	if err := nilStore.Ping(context.Background()); err == nil {
		t.Fatal("Ping on nil pool: want error")
	}
	if _, err := nilStore.SchemaVersion(context.Background()); err == nil {
		t.Fatal("SchemaVersion on nil pool: want error")
	}
	// Unmigrated DB: Ping answers, SchemaVersion errors (no table).
	raw, err := db.Open(filepath.Join(t.TempDir(), "raw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	rawStore := repo.New(raw)
	if err := rawStore.Ping(context.Background()); err != nil {
		t.Fatalf("Ping unmigrated: %v", err)
	}
	if _, err := rawStore.SchemaVersion(context.Background()); err == nil {
		t.Fatal("SchemaVersion unmigrated: want no-table error")
	}
}
