package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/proto/catalogpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type catalogFunc func(context.Context, string) (*catalogpb.Manga, error)

func (f catalogFunc) GetManga(ctx context.Context, request *catalogpb.GetMangaRequest, _ ...grpc.CallOption) (*catalogpb.Manga, error) {
	return f(ctx, request.GetId())
}

type notifierFunc func(context.Context, string, ProgressEvent)

func (f notifierFunc) ProgressUpdated(ctx context.Context, userID string, event ProgressEvent) {
	f(ctx, userID, event)
}

func TestProgressNotifierFiresOnlyAfterCommit(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "library.db")
	store, user := newLibraryStore(t, path)
	catalog := catalogFunc(func(_ context.Context, id string) (*catalogpb.Manga, error) {
		return &catalogpb.Manga{Id: id, TotalChapters: 42}, nil
	})
	var events []ProgressEvent
	notify := notifierFunc(func(ctx context.Context, userID string, event ProgressEvent) {
		entry, err := store.LibraryEntry(ctx, userID, event.MangaID)
		if err != nil || userID != user || entry.Chapter != event.Chapter || entry.Version != event.Version {
			t.Errorf("notifier observed uncommitted or wrong values: %+v, %+v, %v", event, entry, err)
		}
		events = append(events, event)
	})
	service := NewService(store, catalog, notify)
	item, err := service.Add(ctx, user, "manga-001", "reading")
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatal("add notified without a progress update")
	}

	for chapter := int64(2); chapter < 4; chapter++ {
		progress, err := service.UpdateProgress(ctx, user, "manga-001", chapter, nil, nil)
		if err != nil || progress.Chapter != chapter || progress.Version != chapter {
			t.Fatalf("committed progress = %+v, err = %v", progress, err)
		}
		want := ProgressEvent{MangaID: "manga-001", EntryID: item.EntryID, Chapter: chapter, Version: chapter}
		if len(events) != int(chapter-1) || events[chapter-2] != want {
			t.Fatalf("events = %+v, want latest %+v", events, want)
		}
	}
	stale := int64(1)
	if _, err := service.UpdateProgress(ctx, user, "manga-001", 4, &stale, nil); !errors.Is(err, db.ErrProgressVersion) {
		t.Fatalf("stale update = %v", err)
	}
	var invalid InvalidRequest
	if _, err := service.UpdateProgress(ctx, user, "manga-001", 43, nil, nil); !errors.As(err, &invalid) {
		t.Fatalf("invalid chapter = %v", err)
	}

	admin, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	// The UPDATE succeeds, but the deferred foreign key makes COMMIT roll it back.
	if _, err := admin.ExecContext(ctx, `
		CREATE TABLE progress_guard (
			user_id TEXT REFERENCES users(id) DEFERRABLE INITIALLY DEFERRED
		);
		CREATE TRIGGER reject_progress_commit AFTER UPDATE ON reading_progress
		WHEN NEW.chapter = 7 BEGIN
			INSERT INTO progress_guard(user_id) VALUES ('no-such-user');
		END;
	`); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateProgress(ctx, user, "manga-001", 7, nil, nil); err == nil {
		t.Fatal("update committed despite deferred constraint")
	}
	entry, err := store.LibraryEntry(ctx, user, "manga-001")
	if err != nil || entry.Chapter != 3 || entry.Version != 3 || len(events) != 2 {
		t.Fatalf("rejected update changed progress or notifier events: %+v, %+v, %v", entry, events, err)
	}
}

func TestLibraryListLimitsCatalogConcurrencyAndDeadline(t *testing.T) {
	ctx := context.Background()
	store, user := newLibraryStore(t, filepath.Join(t.TempDir(), "bounded.db"))
	for i := range 12 {
		if _, err := store.AddLibraryEntry(ctx, user, fmt.Sprintf("manga-%03d", i+1), "reading"); err != nil {
			t.Fatal(err)
		}
	}
	var active, highWater atomic.Int32
	catalog := catalogFunc(func(ctx context.Context, _ string) (*catalogpb.Manga, error) {
		n := active.Add(1)
		defer active.Add(-1)
		for peak := highWater.Load(); n > peak && !highWater.CompareAndSwap(peak, n); peak = highWater.Load() {
		}
		<-ctx.Done()
		return nil, ctx.Err()
	})
	service := NewService(store, catalog, nil)
	started := time.Now()
	items, err := service.List(ctx, user)
	elapsed := time.Since(started)
	if status.Code(err) != codes.DeadlineExceeded || items != nil {
		t.Fatalf("list = %v, err = %v", items, err)
	}
	if elapsed > catalogDeadline+time.Second {
		t.Fatalf("list timeout was unbounded: %s", elapsed)
	}
	if peak := highWater.Load(); peak < 2 || peak > catalogWorkers || active.Load() != 0 {
		t.Fatalf("in-flight Catalog calls peaked at %d, %d remain", peak, active.Load())
	}
}

func newLibraryStore(t *testing.T, path string) (*db.Store, string) {
	t.Helper()
	store, err := db.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	user, err := store.CreateUser(context.Background(), "Alice", "", "test-hash")
	if err != nil {
		t.Fatal(err)
	}
	return store, user.ID
}
