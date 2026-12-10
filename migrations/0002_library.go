package migrations

var libraryMigration = Migration{
	Name: "0002_library",
	SQL: `
	CREATE TABLE library_entries (
		user_id TEXT NOT NULL,
		manga_id TEXT NOT NULL,
		status TEXT NOT NULL CHECK (status IN ('plan_to_read', 'reading', 'completed', 'dropped')),
		added_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		PRIMARY KEY (user_id, manga_id),
		FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
	);
	CREATE TABLE reading_progress (
		user_id TEXT NOT NULL,
		manga_id TEXT NOT NULL,
		chapter INTEGER NOT NULL DEFAULT 0 CHECK (typeof(chapter) = 'integer' AND chapter >= 0),
		version INTEGER NOT NULL DEFAULT 1 CHECK (typeof(version) = 'integer' AND version >= 1),
		updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
		PRIMARY KEY (user_id, manga_id),
		FOREIGN KEY (user_id, manga_id) REFERENCES library_entries(user_id, manga_id) ON DELETE CASCADE
	);`,
}
