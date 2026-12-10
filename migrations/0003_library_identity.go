package migrations

var libraryIdentityMigration = Migration{
	Name: "0003_library_identity",
	SQL: `
	ALTER TABLE library_entries ADD COLUMN entry_id TEXT NOT NULL DEFAULT '';
	UPDATE library_entries SET entry_id = lower(hex(randomblob(16)));
	CREATE UNIQUE INDEX library_entry_identity ON library_entries(entry_id);
	CREATE TRIGGER library_identity_required BEFORE INSERT ON library_entries
	WHEN NEW.entry_id = '' BEGIN SELECT RAISE(ABORT, 'entry_id is required'); END;
	CREATE TRIGGER library_identity_immutable BEFORE UPDATE OF entry_id ON library_entries
	WHEN NEW.entry_id <> OLD.entry_id BEGIN SELECT RAISE(ABORT, 'entry_id cannot change'); END;
	`,
}
