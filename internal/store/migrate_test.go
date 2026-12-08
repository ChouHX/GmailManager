package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// TestLegacyDatabaseMigration makes sure a database created before the
// provider columns existed is upgraded and its rows are classified.
func TestLegacyDatabaseMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = raw.Exec(`CREATE TABLE accounts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		email TEXT NOT NULL UNIQUE COLLATE NOCASE,
		password_enc TEXT NOT NULL DEFAULT '',
		totp_enc TEXT NOT NULL DEFAULT '',
		app_password_enc TEXT NOT NULL DEFAULT '',
		note TEXT NOT NULL DEFAULT '',
		last_fetch_at INTEGER NOT NULL DEFAULT 0,
		last_fetch_status TEXT NOT NULL DEFAULT '',
		last_fetch_error TEXT NOT NULL DEFAULT '',
		last_fetch_subject TEXT NOT NULL DEFAULT '',
		last_fetch_from TEXT NOT NULL DEFAULT '',
		last_fetch_date INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);
	INSERT INTO accounts (email, app_password_enc, created_at, updated_at) VALUES ('a@gmx.net', 'app', 1, 1);
	INSERT INTO accounts (email, app_password_enc, created_at, updated_at) VALUES ('b@gmail.com', 'app', 1, 1);
	INSERT INTO accounts (email, app_password_enc, created_at, updated_at) VALUES ('c@mail.com', 'app', 1, 1);`)
	if err != nil {
		t.Fatal(err)
	}
	raw.Close()

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	defer st.Close()

	items, _, err := st.List(context.Background(), ListParams{Page: 1, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"a@gmx.net": "gmx", "b@gmail.com": "gmail", "c@mail.com": "mailcom"}
	for _, it := range items {
		if want[it.Email] != it.Provider {
			t.Errorf("%s provider = %q, want %q", it.Email, it.Provider, want[it.Email])
		}
	}
	gmx, total, err := st.List(context.Background(), ListParams{Page: 1, PageSize: 10, Provider: "gmx"})
	if err != nil || total != 1 || gmx[0].Email != "a@gmx.net" {
		t.Fatalf("provider filter: total=%d err=%v", total, err)
	}
}
