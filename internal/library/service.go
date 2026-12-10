package library

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ThanhThien334/MangaHub/internal/db"
	"github.com/ThanhThien334/MangaHub/proto/catalogpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	catalogDeadline = 3 * time.Second
	catalogWorkers  = 4
)

type InvalidRequest string

func (e InvalidRequest) Error() string { return string(e) }

type CatalogError struct{ Err error }

func (e *CatalogError) Error() string { return e.Err.Error() }
func (e *CatalogError) Unwrap() error { return e.Err }

type ProgressEvent struct {
	MangaID string `json:"manga_id"`
	Chapter int64  `json:"chapter"`
	Version int64  `json:"version"`
}

// Notifier receives committed progress changes for one authenticated user.
type Notifier interface {
	ProgressUpdated(ctx context.Context, userID string, event ProgressEvent)
}

type NoopNotifier struct{}

func (NoopNotifier) ProgressUpdated(context.Context, string, ProgressEvent) {}

type mangaCatalog interface {
	GetManga(context.Context, *catalogpb.GetMangaRequest, ...grpc.CallOption) (*catalogpb.Manga, error)
}

type Item struct {
	db.LibraryEntry
	Title         string `json:"title"`
	TotalChapters int32  `json:"total_chapters"`
}

type Service struct {
	store   *db.Store
	catalog mangaCatalog
	notify  Notifier
	slots   chan struct{}
}

func NewService(store *db.Store, catalog mangaCatalog, notifier Notifier) *Service {
	if notifier == nil {
		notifier = NoopNotifier{}
	}
	return &Service{store: store, catalog: catalog, notify: notifier, slots: make(chan struct{}, catalogWorkers)}
}

func (s *Service) List(ctx context.Context, userID string) ([]Item, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogDeadline)
	defer cancel()
	entries, err := s.store.ListLibrary(ctx, userID)
	if err != nil {
		return nil, err
	}
	items := make([]Item, len(entries))
	var workers sync.WaitGroup
	var firstError sync.Once
	var catalogErr error
	count := min(catalogWorkers, len(entries))
	for worker := range count {
		workers.Go(func() {
			for i := worker; i < len(entries); i += count {
				manga, err := s.getManga(ctx, entries[i].MangaID)
				if err != nil {
					firstError.Do(func() {
						catalogErr = err
						cancel()
					})
					return
				}
				items[i] = withMetadata(entries[i], manga)
			}
		})
	}
	workers.Wait()
	if catalogErr != nil {
		return nil, catalogErr
	}
	return items, nil
}

func (s *Service) Add(ctx context.Context, userID, mangaID, readingStatus string) (Item, error) {
	mangaID = strings.TrimSpace(mangaID)
	if err := validateEntry(mangaID, readingStatus); err != nil {
		return Item{}, err
	}
	_, err := s.store.LibraryEntry(ctx, userID, mangaID)
	if err == nil {
		return Item{}, db.ErrLibraryDuplicate
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Item{}, err
	}
	catalogCtx, cancel := context.WithTimeout(ctx, catalogDeadline)
	defer cancel()
	manga, err := s.getManga(catalogCtx, mangaID)
	if err != nil {
		return Item{}, err
	}
	entry, err := s.store.AddLibraryEntry(ctx, userID, mangaID, readingStatus)
	if err != nil {
		return Item{}, err
	}
	return withMetadata(entry, manga), nil
}

func (s *Service) SetStatus(ctx context.Context, userID, mangaID, readingStatus string) (db.LibraryEntry, error) {
	mangaID = strings.TrimSpace(mangaID)
	if err := validateEntry(mangaID, readingStatus); err != nil {
		return db.LibraryEntry{}, err
	}
	return s.store.SetLibraryStatus(ctx, userID, mangaID, readingStatus)
}

func (s *Service) Delete(ctx context.Context, userID, mangaID string) error {
	mangaID = strings.TrimSpace(mangaID)
	if mangaID == "" {
		return InvalidRequest("manga_id is required")
	}
	return s.store.DeleteLibraryEntry(ctx, userID, mangaID)
}

func (s *Service) UpdateProgress(ctx context.Context, userID, mangaID string, chapter int64, expectedVersion *int64) (db.ReadingProgress, error) {
	mangaID = strings.TrimSpace(mangaID)
	if mangaID == "" {
		return db.ReadingProgress{}, InvalidRequest("manga_id is required")
	}
	if chapter < 0 {
		return db.ReadingProgress{}, InvalidRequest("chapter must be nonnegative")
	}
	if expectedVersion != nil && *expectedVersion < 1 {
		return db.ReadingProgress{}, InvalidRequest("expected_version must be a positive integer")
	}
	if _, err := s.store.LibraryEntry(ctx, userID, mangaID); err != nil {
		return db.ReadingProgress{}, err
	}
	catalogCtx, cancel := context.WithTimeout(ctx, catalogDeadline)
	defer cancel()
	manga, err := s.getManga(catalogCtx, mangaID)
	if err != nil {
		return db.ReadingProgress{}, err
	}
	if chapter > int64(manga.GetTotalChapters()) {
		return db.ReadingProgress{}, InvalidRequest("chapter must not exceed total_chapters")
	}

	progress, err := s.store.UpdateReadingProgress(ctx, userID, mangaID, chapter, expectedVersion)
	if err == nil {
		s.notify.ProgressUpdated(ctx, userID, ProgressEvent{MangaID: progress.MangaID, Chapter: progress.Chapter, Version: progress.Version})
	}
	return progress, err
}

func (s *Service) getManga(ctx context.Context, id string) (*catalogpb.Manga, error) {
	if s.catalog == nil {
		return nil, &CatalogError{status.Error(codes.Unavailable, "catalog service is unavailable")}
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return nil, &CatalogError{status.FromContextError(ctx.Err()).Err()}
	}
	manga, err := s.catalog.GetManga(ctx, &catalogpb.GetMangaRequest{Id: id})
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			err = status.FromContextError(err).Err()
		}
		return nil, &CatalogError{err}
	}
	if manga == nil || manga.GetId() != id || manga.GetTotalChapters() < 0 {
		return nil, &CatalogError{status.Error(codes.Internal, "invalid catalog response")}
	}
	return manga, nil
}

func validateEntry(mangaID, readingStatus string) error {
	if mangaID == "" {
		return InvalidRequest("manga_id is required")
	}
	switch readingStatus {
	case "plan_to_read", "reading", "completed", "dropped":
		return nil
	default:
		return InvalidRequest("status must be plan_to_read, reading, completed, or dropped")
	}
}

func withMetadata(entry db.LibraryEntry, manga *catalogpb.Manga) Item {
	return Item{LibraryEntry: entry, Title: manga.GetTitle(), TotalChapters: manga.GetTotalChapters()}
}
