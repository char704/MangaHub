package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestMigrationsAreIdempotent(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mangahub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := Migrate(context.Background(), store.conn); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.conn.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("migration count = %d, want 2", count)
	}
}

func TestUsernamesAreCaseInsensitiveAndUnique(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mangahub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	created, err := store.CreateUser(ctx, "Alice", "", "hash")
	if err != nil {
		t.Fatal(err)
	}
	found, err := store.UserByUsername(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if found.ID != created.ID {
		t.Fatalf("found id = %q, want %q", found.ID, created.ID)
	}
	if _, err := store.CreateUser(ctx, "alice", "", "hash"); !errors.Is(err, ErrUserConflict) {
		t.Fatalf("duplicate error = %v, want ErrUserConflict", err)
	}
}

func TestUserPersistsAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mangahub.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	created, err := store.CreateUser(context.Background(), "persisted", "", "stored-hash")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	found, err := reopened.UserByUsername(context.Background(), "persisted")
	if err != nil {
		t.Fatal(err)
	}
	if found.ID != created.ID || found.PasswordHash != "stored-hash" {
		t.Fatalf("reopened user = %+v, want id %q and stored hash", found, created.ID)
	}
}

func TestOpenAppliesPragmasToConnections(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "mangahub.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	first, err := store.conn.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := store.conn.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	for _, conn := range []*sql.Conn{first, second} {
		var foreignKeys int
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
			t.Fatal(err)
		}
		if foreignKeys != 1 {
			t.Fatalf("foreign_keys = %d, want 1", foreignKeys)
		}
		var journalMode string
		if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
			t.Fatal(err)
		}
		if journalMode != "wal" {
			t.Fatalf("journal_mode = %q, want wal", journalMode)
		}
		var busyTimeout int
		if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
			t.Fatal(err)
		}
		if busyTimeout != 5000 {
			t.Fatalf("busy_timeout = %d, want 5000", busyTimeout)
		}
	}
}
