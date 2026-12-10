package db

import (
	"context"
	"database/sql"
	"errors"
)

var (
	ErrLibraryDuplicate = errors.New("library entry already exists")
	ErrProgressVersion  = errors.New("reading progress version does not match")
)

type ReadingProgress struct {
	MangaID   string `json:"manga_id"`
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
	SELECT l.manga_id, l.status, l.added_at, p.chapter, p.version, p.updated_at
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

	entry := LibraryEntry{ReadingProgress: ReadingProgress{MangaID: mangaID}, Status: status}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO library_entries(user_id, manga_id, status) VALUES (?, ?, ?)
		ON CONFLICT(user_id, manga_id) DO NOTHING RETURNING added_at`, userID, mangaID, status).Scan(&entry.AddedAt)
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

func (s *Store) SetLibraryStatus(ctx context.Context, userID, mangaID, status string) (LibraryEntry, error) {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return LibraryEntry{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE library_entries SET status = ? WHERE user_id = ? AND manga_id = ?`,
		status, userID, mangaID); err != nil {
		return LibraryEntry{}, err
	}
	entry, err := scanLibraryEntry(tx.QueryRowContext(ctx, librarySelect+` AND l.manga_id = ?`, userID, mangaID))
	if err != nil {
		return LibraryEntry{}, err
	}
	if err := tx.Commit(); err != nil {
		return LibraryEntry{}, err
	}
	return entry, nil
}

func (s *Store) DeleteLibraryEntry(ctx context.Context, userID, mangaID string) error {
	result, err := s.conn.ExecContext(ctx, `DELETE FROM library_entries WHERE user_id = ? AND manga_id = ?`, userID, mangaID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err == nil && affected == 0 {
		return sql.ErrNoRows
	}
	return err
}

func (s *Store) UpdateReadingProgress(ctx context.Context, userID, mangaID string, chapter int64, expectedVersion *int64) (ReadingProgress, error) {
	tx, err := s.conn.BeginTx(ctx, nil)
	if err != nil {
		return ReadingProgress{}, err
	}
	defer tx.Rollback()

	progress := ReadingProgress{MangaID: mangaID}
	err = tx.QueryRowContext(ctx, `
		UPDATE reading_progress
		SET chapter = ?, version = version + 1, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE user_id = ? AND manga_id = ? AND (? IS NULL OR version = ?)
		RETURNING chapter, version, updated_at`, chapter, userID, mangaID, expectedVersion, expectedVersion).
		Scan(&progress.Chapter, &progress.Version, &progress.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		// The conditional write acquired the writer lock. Read the conflict snapshot before releasing it.
		err = tx.QueryRowContext(ctx, `
			SELECT chapter, version, updated_at FROM reading_progress WHERE user_id = ? AND manga_id = ?`, userID, mangaID).
			Scan(&progress.Chapter, &progress.Version, &progress.UpdatedAt)
		if err == nil {
			return progress, ErrProgressVersion
		}
	}
	if err != nil {
		return ReadingProgress{}, err
	}
	if err := tx.Commit(); err != nil {
		return ReadingProgress{}, err
	}
	return progress, nil
}

func scanLibraryEntry(row interface{ Scan(...any) error }) (LibraryEntry, error) {
	var entry LibraryEntry
	err := row.Scan(&entry.MangaID, &entry.Status, &entry.AddedAt, &entry.Chapter, &entry.Version, &entry.UpdatedAt)
	return entry, err
}
