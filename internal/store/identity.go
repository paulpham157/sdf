package store

// migrateRecordIdentity adds records.dedup_key and records.event_time, and
// the partial unique index that makes ON CONFLICT(dedup_key) ignore a
// replay. Rows already stored keep NULL dedup_key, and NULL is not unique,
// so those rows are left as they are. A read-only open does not call this.
func (s *Store) migrateRecordIdentity() error {
	if err := s.addMissingTypedColumns("records", []column{
		{name: "dedup_key", typ: "TEXT"},
		{name: "event_time", typ: "INTEGER"},
	}); err != nil {
		return err
	}
	_, err := s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_records_dedup_key ON records(dedup_key) WHERE dedup_key IS NOT NULL`)
	if err != nil && sqliteCode(err)&0xff == sqliteReadonly {
		// A file this process cannot write keeps the rows it has. Reads do
		// not need the index. A later writable open creates it.
		return nil
	}
	return err
}
