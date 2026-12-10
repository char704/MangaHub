package db

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ThanhThien334/MangaHub/migrations"
)

func TestLibraryMigrationUpgradesExistingUsers(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "previous-schema.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if _, err := old.ExecContext(ctx, migrations.All[0].SQL); err != nil {
		t.Fatal(err)
	}
	if _, err := old.ExecContext(ctx, `
		CREATE TABLE schema_migrations (version TEXT PRIMARY KEY NOT NULL, applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
		INSERT INTO schema_migrations(version) VALUES ('0001_users');
		INSERT INTO users(id, username, email, password_hash, created_at)
		VALUES ('existing-user', 'Alice', 'alice@example.test', 'old-password-hash', '2025-01-01 12:00:00');
	`); err != nil {
		t.Fatal(err)
	}
	before, err := scanUser(old.QueryRowContext(ctx, "SELECT "+userColumns+" FROM users WHERE id = ?", "existing-user"))
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	upgraded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer upgraded.Close()
	user, err := upgraded.UserByUsername(ctx, "alice")
	if err != nil || user != before {
		t.Fatalf("existing user after migration = %+v, want %+v, err = %v", user, before, err)
	}
	entry, err := upgraded.AddLibraryEntry(ctx, user.ID, "manga-001", "reading")
	if err != nil || entry.Version != 1 || entry.Chapter != 0 {
		t.Fatalf("upgraded library = %+v, err = %v", entry, err)
	}
}

func TestLibraryIdentityMigrationBackfillsOldProgress(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "previous-library.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	for _, query := range []string{
		migrations.All[0].SQL, migrations.All[1].SQL,
		`CREATE TABLE schema_migrations (version TEXT PRIMARY KEY NOT NULL, applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP);
		  INSERT INTO schema_migrations(version) VALUES ('0001_users'), ('0002_library');
		  INSERT INTO users(id, username, password_hash) VALUES ('alice-id', 'alice', 'test-hash');
		  INSERT INTO library_entries(user_id, manga_id, status) VALUES ('alice-id', 'manga-001', 'reading'), ('alice-id', 'manga-002', 'completed');
		  INSERT INTO reading_progress(user_id, manga_id, chapter, version) VALUES ('alice-id', 'manga-001', 12, 4), ('alice-id', 'manga-002', 8, 3)`,
	} {
		if _, err := old.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	store := openLibraryTestStore(t, path)
	items, err := store.ListLibrary(ctx, "alice-id")
	if err != nil || len(items) != 2 || items[0].EntryID == "" || items[1].EntryID == "" || items[0].EntryID == items[1].EntryID ||
		items[0].Chapter != 12 || items[0].Version != 4 || items[1].Chapter != 8 || items[1].Version != 3 {
		t.Fatalf("backfilled library = %+v, err = %v", items, err)
	}
	if err := Migrate(ctx, store.conn); err != nil {
		t.Fatal(err)
	}
	kept, err := store.LibraryEntry(ctx, "alice-id", "manga-001")
	if err != nil || kept != items[0] {
		t.Fatalf("rerun changed entry identity: %+v, %v", kept, err)
	}
}

func TestLibraryConstraintsAndCascade(t *testing.T) {
	ctx := context.Background()
	store := openLibraryTestStore(t, filepath.Join(t.TempDir(), "fresh.db"))
	user, err := store.CreateUser(ctx, "Alice", "", "test-hash")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		query string
		args  []any
	}{
		{"library user foreign key", "INSERT INTO library_entries(user_id,manga_id,status,entry_id) VALUES (?,?,?,?)", []any{"ghost", "manga-001", "reading", "test-id"}},
		{"progress composite foreign key", "INSERT INTO reading_progress(user_id,manga_id) VALUES (?,?)", []any{user.ID, "manga-001"}},
		{"library status check", "INSERT INTO library_entries(user_id,manga_id,status,entry_id) VALUES (?,?,?,?)", []any{user.ID, "manga-001", "unknown", "test-id"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := store.conn.ExecContext(ctx, tc.query, tc.args...); err == nil {
				t.Fatal("constraint accepted invalid data")
			}
		})
	}

	entry, err := store.AddLibraryEntry(ctx, user.ID, "manga-001", "reading")
	if err != nil || entry.Chapter != 0 || entry.Version != 1 || entry.AddedAt == "" || entry.UpdatedAt == "" {
		t.Fatalf("entry = %+v, err = %v", entry, err)
	}
	if _, err := store.AddLibraryEntry(ctx, user.ID, "manga-001", "completed"); !errors.Is(err, ErrLibraryDuplicate) {
		t.Fatalf("duplicate add = %v", err)
	}
	for _, chapter := range []any{-1, 1.5} {
		if _, err := store.conn.ExecContext(ctx, "UPDATE reading_progress SET chapter = ? WHERE user_id = ?", chapter, user.ID); err == nil {
			t.Fatalf("accepted invalid chapter %v", chapter)
		}
	}
	if _, err := store.conn.ExecContext(ctx, "UPDATE reading_progress SET version = 0 WHERE user_id = ?", user.ID); err == nil {
		t.Fatal("accepted invalid version")
	}
	if err := store.DeleteLibraryEntry(ctx, user.ID, "manga-001", nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.conn.QueryRowContext(ctx, "SELECT count(*) FROM reading_progress WHERE user_id = ?", user.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("progress rows after delete = %d, err = %v", count, err)
	}
	readded, err := store.AddLibraryEntry(ctx, user.ID, "manga-001", "plan_to_read")
	if err != nil || readded.Chapter != 0 || readded.Version != 1 {
		t.Fatalf("re-added entry = %+v, err = %v", readded, err)
	}
}

func TestLibraryAddRollsBackIfProgressInsertFails(t *testing.T) {
	ctx := context.Background()
	store := openLibraryTestStore(t, filepath.Join(t.TempDir(), "atomic.db"))
	user, err := store.CreateUser(ctx, "Alice", "", "test-hash")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.conn.ExecContext(ctx, `CREATE TRIGGER reject_initial_progress
		BEFORE INSERT ON reading_progress BEGIN SELECT RAISE(ABORT, 'reject initial progress'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AddLibraryEntry(ctx, user.ID, "manga-001", "reading"); err == nil {
		t.Fatal("add succeeded despite failing initial progress insert")
	}
	var count int
	if err := store.conn.QueryRowContext(ctx, "SELECT count(*) FROM library_entries WHERE user_id = ?", user.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial library rows = %d, err = %v", count, err)
	}
}

func TestLibraryAndProgressPersistAfterReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "persistent.db")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	user, err := store.CreateUser(ctx, "Alice", "", "test-hash")
	if err != nil {
		t.Fatal(err)
	}
	entry, err := store.AddLibraryEntry(ctx, user.ID, "manga-001", "completed")
	if err != nil {
		t.Fatal(err)
	}
	progress, err := store.UpdateReadingProgress(ctx, user.ID, "manga-001", 12, nil, nil)
	if err != nil || progress.Chapter != 12 || progress.Version != 2 {
		t.Fatalf("progress = %+v, err = %v", progress, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := openLibraryTestStore(t, path)
	got, err := reopened.LibraryEntry(ctx, user.ID, "manga-001")
	if err != nil || got.Status != entry.Status || got.AddedAt != entry.AddedAt || got.ReadingProgress != progress {
		t.Fatalf("reopened entry = %+v, err = %v", got, err)
	}
}

func openLibraryTestStore(t *testing.T, path string) *Store {
	t.Helper()
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}
