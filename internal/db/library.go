package db

import (
	"context"
	"database/sql"
	"errors"

	"github.com/google/uuid"
)

var (
	ErrLibraryDuplicate = errors.New("library entry already exists")
	ErrProgressVersion  = errors.New("reading progress version does not match")
	ErrEntryIdentity    = errors.New("library entry identity does not match")
)

type ReadingProgress struct {
	MangaID   string `json:"manga_id"`
	EntryID   string `json:"entry_id"`
	Chapter   int64  `json:"chapter"`
	Version   int64  `json:"version"`
	UpdatedAt string `json:"updated_at"`
}

type LibraryEntry struct {
	ReadingProgress
	Status  string `json:"status"`
	AddedAt string `json:"added_at"`
}

const librarySelect = `
	SELECT l.manga_id, l.entry_id, l.status, l.added_at, p.chapter, p.version, p.updated_at
	FROM library_entries l JOIN reading_progress p USING (user_id, manga_id)
	WHERE l.user_id = ?`

func (s *Store) ListLibrary(ctx context.Context, userID string) ([]LibraryEntry, error) {
	rows, err := s.conn.QueryContext(ctx, librarySelect+` ORDER BY l.added_at DESC, l.manga_id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]LibraryEntry, 0)
	for rows.Next() {
		entry, err := scanLibraryEntry(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, entry)
	}
	return items, rows.Err()
}

func (s *Store) LibraryEntry(ctx context.Context, userID, mangaID string) (LibraryEntry, error) {
	return scanLibraryEntry(s.conn.QueryRowContext(ctx, librarySelect+` AND l.manga_id = ?`, userID, mangaID))
}

func (s *Store) AddLibraryEntry(ctx context.Context, userID, mangaID, status string) (LibraryEntry, error) {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return LibraryEntry{}, err
	}
	defer tx.Rollback()

	entry := LibraryEntry{ReadingProgress: ReadingProgress{MangaID: mangaID, EntryID: uuid.NewString()}, Status: status}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO library_entries(user_id, manga_id, status, entry_id) VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id, manga_id) DO NOTHING RETURNING added_at`, userID, mangaID, status, entry.EntryID).Scan(&entry.AddedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return LibraryEntry{}, ErrLibraryDuplicate
	}
	if err != nil {
		return LibraryEntry{}, err
	}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO reading_progress(user_id, manga_id) VALUES (?, ?)
		RETURNING chapter, version, updated_at`, userID, mangaID).Scan(&entry.Chapter, &entry.Version, &entry.UpdatedAt)
	if err != nil {
		return LibraryEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return LibraryEntry{}, err
	}
	return entry, nil
}

func (s *Store) SetLibraryStatus(ctx context.Context, userID, mangaID, status string, expectedEntryID *string) (LibraryEntry, error) {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return LibraryEntry{}, err
	}
	defer tx.Rollback()
	update, err := tx.ExecContext(ctx, `UPDATE library_entries SET status = ? WHERE user_id = ? AND manga_id = ? AND (? IS NULL OR entry_id = ?)`,
		status, userID, mangaID, expectedEntryID, expectedEntryID)
	if err != nil {
		return LibraryEntry{}, err
	}
	changed, err := update.RowsAffected()
	if err != nil {
		return LibraryEntry{}, err
	}
	entry, err := scanLibraryEntry(tx.QueryRowContext(ctx, librarySelect+` AND l.manga_id = ?`, userID, mangaID))
	if err != nil {
		return LibraryEntry{}, err
	}
	if changed == 0 {
		return LibraryEntry{}, ErrEntryIdentity
	}
	if err := tx.Commit(); err != nil {
		return LibraryEntry{}, err
	}
	return entry, nil
}

func (s *Store) DeleteLibraryEntry(ctx context.Context, userID, mangaID string, expectedEntryID *string) error {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `DELETE FROM library_entries WHERE user_id = ? AND manga_id = ? AND (? IS NULL OR entry_id = ?)`,
		userID, mangaID, expectedEntryID, expectedEntryID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		var existing string
		if err := tx.QueryRowContext(ctx, `SELECT entry_id FROM library_entries WHERE user_id = ? AND manga_id = ?`, userID, mangaID).Scan(&existing); err != nil {
			return err
		}
		return ErrEntryIdentity
	}
	return tx.Commit()
}

func (s *Store) UpdateReadingProgress(ctx context.Context, userID, mangaID string, chapter int64, expectedVersion *int64, expectedEntryID *string) (ReadingProgress, error) {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return ReadingProgress{}, err
	}
	defer tx.Rollback()

	update, err := tx.ExecContext(ctx, `
		UPDATE reading_progress
		SET chapter = ?, version = version + 1, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE user_id = ? AND manga_id = ? AND (? IS NULL OR version = ?)
		  AND (? IS NULL OR EXISTS (SELECT 1 FROM library_entries WHERE user_id = ? AND manga_id = ? AND entry_id = ?))`,
		chapter, userID, mangaID, expectedVersion, expectedVersion, expectedEntryID, userID, mangaID, expectedEntryID)
	if err != nil {
		return ReadingProgress{}, err
	}
	changed, err := update.RowsAffected()
	if err != nil {
		return ReadingProgress{}, err
	}
	// Read the current identity and progress while the conditional write holds the writer lock.
	entry, readErr := scanLibraryEntry(tx.QueryRowContext(ctx, librarySelect+` AND l.manga_id = ?`, userID, mangaID))
	if readErr != nil {
		return ReadingProgress{}, readErr
	}
	if changed == 0 {
		return entry.ReadingProgress, ErrProgressVersion
	}
	if err := tx.Commit(); err != nil {
		return ReadingProgress{}, err
	}
	return entry.ReadingProgress, nil
}

func scanLibraryEntry(row interface{ Scan(...any) error }) (LibraryEntry, error) {
	var entry LibraryEntry
	err := row.Scan(&entry.MangaID, &entry.EntryID, &entry.Status, &entry.AddedAt, &entry.Chapter, &entry.Version, &entry.UpdatedAt)
	return entry, err
}
