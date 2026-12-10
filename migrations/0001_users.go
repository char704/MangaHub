package migrations

type Migration struct {
	Name string
	SQL  string
}

var All = []Migration{{
	Name: "0001_users",
	SQL: `CREATE TABLE users (
		id TEXT PRIMARY KEY,
		username TEXT NOT NULL UNIQUE COLLATE NOCASE,
		email TEXT UNIQUE,
		password_hash TEXT NOT NULL,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);`,
}, libraryMigration, libraryIdentityMigration}
