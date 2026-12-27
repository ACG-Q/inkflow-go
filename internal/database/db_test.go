package database

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestInitAppliesPragmasToEveryConnection(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "templates.db")
	if err := Init(dbPath); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { DB.Close() })

	// Hold two connections at once to make sure PRAGMAs are not only set on
	// the first connection that happened to run during Init.
	c1, err := DB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close()
	c2, err := DB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()

	for idx, conn := range []*sql.Conn{c1, c2} {
		var busyTimeout, foreignKeys, synchronous, tempStore int
		var journalMode string
		if err := conn.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
			t.Fatalf("conn %d busy_timeout: %v", idx, err)
		}
		if err := conn.QueryRowContext(t.Context(), "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
			t.Fatalf("conn %d foreign_keys: %v", idx, err)
		}
		if err := conn.QueryRowContext(t.Context(), "PRAGMA synchronous").Scan(&synchronous); err != nil {
			t.Fatalf("conn %d synchronous: %v", idx, err)
		}
		if err := conn.QueryRowContext(t.Context(), "PRAGMA temp_store").Scan(&tempStore); err != nil {
			t.Fatalf("conn %d temp_store: %v", idx, err)
		}
		if err := conn.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&journalMode); err != nil {
			t.Fatalf("conn %d journal_mode: %v", idx, err)
		}
		if busyTimeout != 5000 || foreignKeys != 1 || synchronous != 1 || tempStore != 2 || journalMode != "wal" {
			t.Errorf("conn %d unexpected pragmas: busy_timeout=%d foreign_keys=%d synchronous=%d temp_store=%d journal_mode=%s",
				idx, busyTimeout, foreignKeys, synchronous, tempStore, journalMode)
		}
	}
}
