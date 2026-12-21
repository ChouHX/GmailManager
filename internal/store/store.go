// Package store persists accounts in SQLite.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"gmailmanager/internal/provider"

	_ "modernc.org/sqlite"
)

// ErrNotFound is returned when a record does not exist.
var ErrNotFound = errors.New("not found")

// ErrDuplicate is returned when an email already exists.
var ErrDuplicate = errors.New("duplicate email")

// Account is a stored mailbox credential set.
type Account struct {
	ID          int64  `json:"id"`
	Email       string `json:"email"`
	Provider    string `json:"provider"`
	Password    string `json:"password"`
	TOTPSecret  string `json:"totpSecret"`
	AppPassword string `json:"appPassword"`
	Note        string `json:"note"`
	// GraphToken is a static Microsoft Graph access token for Outlook accounts.
	// GraphClientID + GraphRefreshToken enable the OAuth refresh flow, which is
	// the preferred way (the access token is then fetched on demand).
	// All three are encrypted at rest.
	GraphToken        string `json:"graphToken"`
	GraphClientID     string `json:"graphClientId"`
	GraphRefreshToken string `json:"graphRefreshToken"`
	// IMAPHost / IMAPPort override the provider defaults when set.
	IMAPHost string `json:"imapHost"`
	IMAPPort int    `json:"imapPort"`

	LastFetchAt      int64  `json:"lastFetchAt"`
	LastFetchStatus  string `json:"lastFetchStatus"`
	LastFetchError   string `json:"lastFetchError"`
	LastFetchSubject string `json:"lastFetchSubject"`
	LastFetchFrom    string `json:"lastFetchFrom"`
	LastFetchDate    int64  `json:"lastFetchDate"`
	LastFetchSeen    bool   `json:"lastFetchSeen"`

	CreatedAt int64 `json:"createdAt"`
	UpdatedAt int64 `json:"updatedAt"`
}

// Store wraps the SQLite database.
type Store struct {
	db *sql.DB
}

// Open initialises the database file and schema.
func Open(path string) (*Store, error) {
	dsn := path
	if !strings.HasPrefix(path, "file:") {
		dsn = "file:" + url.PathEscape(path)
	}
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	dsn += sep + "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.backfillProviders(false); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

// DB exposes the raw handle so tests can seed rows directly.
func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS accounts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL UNIQUE COLLATE NOCASE,
	provider TEXT NOT NULL DEFAULT 'gmail',
	password_enc TEXT NOT NULL DEFAULT '',
	totp_enc TEXT NOT NULL DEFAULT '',
	app_password_enc TEXT NOT NULL DEFAULT '',
	graph_token_enc TEXT NOT NULL DEFAULT '',
	graph_client_id_enc TEXT NOT NULL DEFAULT '',
	graph_refresh_enc TEXT NOT NULL DEFAULT '',
	note TEXT NOT NULL DEFAULT '',
	imap_host TEXT NOT NULL DEFAULT '',
	imap_port INTEGER NOT NULL DEFAULT 0,
	last_fetch_at INTEGER NOT NULL DEFAULT 0,
	last_fetch_status TEXT NOT NULL DEFAULT '',
	last_fetch_error TEXT NOT NULL DEFAULT '',
	last_fetch_subject TEXT NOT NULL DEFAULT '',
	last_fetch_from TEXT NOT NULL DEFAULT '',
	last_fetch_date INTEGER NOT NULL DEFAULT 0,
	last_fetch_seen INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_accounts_email ON accounts(email);

CREATE TABLE IF NOT EXISTS fetch_links (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	account_id INTEGER NOT NULL,
	token TEXT NOT NULL UNIQUE,
	label TEXT NOT NULL DEFAULT '',
	revoked INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL DEFAULT 0,
	use_count INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_links_account ON fetch_links(account_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_links_token ON fetch_links(token);

CREATE TABLE IF NOT EXISTS watches (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	account_id INTEGER NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	enabled INTEGER NOT NULL DEFAULT 1,
	subject TEXT NOT NULL DEFAULT '',
	from_addr TEXT NOT NULL DEFAULT '',
	provider TEXT NOT NULL DEFAULT '',
	folder TEXT NOT NULL DEFAULT 'inbox',
	interval_seconds INTEGER NOT NULL DEFAULT 300,
	webhook_url TEXT NOT NULL DEFAULT '',
	last_run_at INTEGER NOT NULL DEFAULT 0,
	last_status TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '',
	last_hit_at INTEGER NOT NULL DEFAULT 0,
	last_hit_count INTEGER NOT NULL DEFAULT 0,
	total_hits INTEGER NOT NULL DEFAULT 0,
	last_notified_at INTEGER NOT NULL DEFAULT 0,
	last_duration_ms INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_watches_account ON watches(account_id);
CREATE INDEX IF NOT EXISTS idx_watches_enabled ON watches(enabled);
`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	// Additive migrations for databases created by older versions.
	additive := [][3]string{
		{"accounts", "last_fetch_seen", "INTEGER NOT NULL DEFAULT 0"},
		{"accounts", "provider", "TEXT NOT NULL DEFAULT 'gmail'"},
		{"accounts", "imap_host", "TEXT NOT NULL DEFAULT ''"},
		{"accounts", "imap_port", "INTEGER NOT NULL DEFAULT 0"},
		{"accounts", "graph_token_enc", "TEXT NOT NULL DEFAULT ''"},
		{"accounts", "graph_client_id_enc", "TEXT NOT NULL DEFAULT ''"},
		{"accounts", "graph_refresh_enc", "TEXT NOT NULL DEFAULT ''"},
		{"watches", "provider", "TEXT NOT NULL DEFAULT ''"},
	}
	providerAdded := false
	for _, c := range additive {
		added, err := s.addColumnIfMissing(c[0], c[1], c[2])
		if err != nil {
			return err
		}
		if added && c[1] == "provider" {
			providerAdded = true
		}
	}
	// A database from before multi-provider support: classify every existing
	// row once from its domain, otherwise all of them would look like Gmail.
	if providerAdded {
		return s.backfillProviders(true)
	}
	return s.backfillProviders(false)
}

// backfillProviders fills the provider column of rows created before the
// column existed. Detection is domain-based, so it needs no network access.
// When all is true every row is re-classified (one-time legacy migration);
// otherwise only rows still holding an empty value are touched.
func (s *Store) backfillProviders(all bool) error {
	query := `SELECT id, email FROM accounts WHERE provider = '' OR provider IS NULL`
	if all {
		query = `SELECT id, email FROM accounts`
	}
	rows, err := s.db.Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pending struct {
		id    int64
		email string
	}
	var todo []pending
	for rows.Next() {
		var p pending
		if err := rows.Scan(&p.id, &p.email); err != nil {
			return err
		}
		todo = append(todo, p)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, p := range todo {
		key := provider.Detect(p.email)
		if key == "" {
			key = provider.Gmail
		}
		if _, err := s.db.Exec(`UPDATE accounts SET provider = ? WHERE id = ?`, string(key), p.id); err != nil {
			return err
		}
	}
	return nil
}

// addColumnIfMissing adds a column and reports whether it was actually added.
func (s *Store) addColumnIfMissing(table, column, definition string) (bool, error) {
	rows, err := s.db.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return false, err
	}
	present := false
	for rows.Next() {
		var (
			cid     int
			name    string
			ctype   string
			notnull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return false, err
		}
		if strings.EqualFold(name, column) {
			present = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	rows.Close()
	if present {
		return false, nil
	}
	if _, err := s.db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + definition); err != nil {
		return false, err
	}
	return true, nil
}

const accountColumns = `id, email, provider, password_enc, totp_enc, app_password_enc, graph_token_enc, graph_client_id_enc, graph_refresh_enc, note, imap_host, imap_port,
	last_fetch_at, last_fetch_status, last_fetch_error, last_fetch_subject, last_fetch_from, last_fetch_date, last_fetch_seen,
	created_at, updated_at`

type scanner interface {
	Scan(dest ...any) error
}

func scanAccount(row scanner) (Account, error) {
	var a Account
	err := row.Scan(&a.ID, &a.Email, &a.Provider, &a.Password, &a.TOTPSecret, &a.AppPassword, &a.GraphToken,
		&a.GraphClientID, &a.GraphRefreshToken, &a.Note, &a.IMAPHost, &a.IMAPPort,
		&a.LastFetchAt, &a.LastFetchStatus, &a.LastFetchError, &a.LastFetchSubject, &a.LastFetchFrom, &a.LastFetchDate, &a.LastFetchSeen,
		&a.CreatedAt, &a.UpdatedAt)
	if a.Provider == "" {
		a.Provider = string(provider.Gmail)
	}
	return a, err
}

// ListParams controls pagination and filtering.
type ListParams struct {
	Page     int
	PageSize int
	Query    string
	// Provider limits the list to one mail provider. Empty means all of them.
	Provider string
}

// Normalize clamps pagination values.
func (p *ListParams) Normalize() {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.PageSize < 1 {
		p.PageSize = 10
	}
	if p.PageSize > 200 {
		p.PageSize = 200
	}
	p.Query = strings.TrimSpace(p.Query)
}

// List returns a page of accounts plus the total count.
func (s *Store) List(ctx context.Context, p ListParams) ([]Account, int, error) {
	p.Normalize()
	var conds []string
	var args []any
	if p.Query != "" {
		conds = append(conds, "(email LIKE ? OR note LIKE ?)")
		like := "%" + p.Query + "%"
		args = append(args, like, like)
	}
	if p.Provider != "" {
		conds = append(conds, "provider = ?")
		args = append(args, p.Provider)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM accounts"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	q := "SELECT " + accountColumns + " FROM accounts" + where + " ORDER BY id DESC LIMIT ? OFFSET ?"
	args = append(args, p.PageSize, (p.Page-1)*p.PageSize)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]Account, 0, p.PageSize)
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, total, rows.Err()
}

// AllAccounts returns every account of one provider (or all when provider is
// empty), oldest id first. Used by watch tasks scoped to a whole pool or a
// provider category.
func (s *Store) AllAccounts(ctx context.Context, provider string) ([]Account, error) {
	q := "SELECT " + accountColumns + " FROM accounts"
	var args []any
	if p := strings.ToLower(strings.TrimSpace(provider)); p != "" {
		q += " WHERE provider = ?"
		args = append(args, p)
	}
	q += " ORDER BY id ASC"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Account{}
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Get returns one account by id.
func (s *Store) Get(ctx context.Context, id int64) (Account, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM accounts WHERE id = ?", id)
	a, err := scanAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// GetMany returns accounts matching the given ids.
func (s *Store) GetMany(ctx context.Context, ids []int64) ([]Account, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	holders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		holders[i] = "?"
		args[i] = id
	}
	q := "SELECT " + accountColumns + " FROM accounts WHERE id IN (" + strings.Join(holders, ",") + ") ORDER BY id DESC"
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Create inserts a new account. Encrypted columns must already be encrypted.
func (s *Store) Create(ctx context.Context, a Account) (int64, error) {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO accounts (email, provider, password_enc, totp_enc, app_password_enc, graph_token_enc,
			graph_client_id_enc, graph_refresh_enc, note, imap_host, imap_port, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		normalizeEmail(a.Email), NormalizeProvider(a.Provider), a.Password, a.TOTPSecret, a.AppPassword, a.GraphToken,
		a.GraphClientID, a.GraphRefreshToken, a.Note, a.IMAPHost, a.IMAPPort, now, now)
	if err != nil {
		if isUniqueErr(err) {
			return 0, ErrDuplicate
		}
		return 0, err
	}
	return res.LastInsertId()
}

// Update writes the editable fields of an account.
func (s *Store) Update(ctx context.Context, a Account) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET email = ?, provider = ?, password_enc = ?, totp_enc = ?, app_password_enc = ?,
		 graph_token_enc = ?, graph_client_id_enc = ?, graph_refresh_enc = ?, note = ?, imap_host = ?, imap_port = ?,
		 updated_at = ?
		 WHERE id = ?`,
		normalizeEmail(a.Email), NormalizeProvider(a.Provider), a.Password, a.TOTPSecret, a.AppPassword, a.GraphToken,
		a.GraphClientID, a.GraphRefreshToken, a.Note, a.IMAPHost, a.IMAPPort, time.Now().Unix(), a.ID)
	if err != nil {
		if isUniqueErr(err) {
			return ErrDuplicate
		}
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetGraphRefreshToken stores a rotated OAuth refresh token for one mailbox.
func (s *Store) SetGraphRefreshToken(ctx context.Context, email, encryptedToken string) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET graph_refresh_enc = ?, updated_at = ? WHERE email = ?`,
		encryptedToken, time.Now().Unix(), normalizeEmail(email))
	return err
}

// SetPassword replaces the stored account password (already encrypted) and
// returns ErrNotFound when the account does not exist.
func (s *Store) SetPassword(ctx context.Context, id int64, encrypted string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET password_enc = ?, updated_at = ? WHERE id = ?`,
		encrypted, time.Now().Unix(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetNotes writes the same note to many accounts. An empty note clears it.
// It returns the number of rows that actually changed.
func (s *Store) SetNotes(ctx context.Context, ids []int64, note string) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	holders := make([]string, len(ids))
	args := make([]any, 0, len(ids)+2)
	args = append(args, strings.TrimSpace(note), time.Now().Unix())
	for i, id := range ids {
		holders[i] = "?"
		args = append(args, id)
	}
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET note = ?, updated_at = ? WHERE id IN (`+strings.Join(holders, ",")+`)`, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SetNotesByProvider writes the same note to every account of one provider.
func (s *Store) SetNotesByProvider(ctx context.Context, providerKey, note string) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET note = ?, updated_at = ? WHERE provider = ?`,
		strings.TrimSpace(note), time.Now().Unix(), NormalizeProvider(providerKey))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Delete removes one account.
func (s *Store) Delete(ctx context.Context, id int64) error {
	if err := s.DeleteLinksForAccount(ctx, id); err != nil {
		return err
	}
	if err := s.DeleteWatchesForAccount(ctx, id); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, "DELETE FROM accounts WHERE id = ?", id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteMany removes accounts by id and returns the number removed.
func (s *Store) DeleteMany(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	holders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		holders[i] = "?"
		args[i] = id
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM fetch_links WHERE account_id IN ("+strings.Join(holders, ",")+")", args...); err != nil {
		return 0, err
	}
	if _, err := s.db.ExecContext(ctx, "DELETE FROM watches WHERE account_id IN ("+strings.Join(holders, ",")+")", args...); err != nil {
		return 0, err
	}
	res, err := s.db.ExecContext(ctx, "DELETE FROM accounts WHERE id IN ("+strings.Join(holders, ",")+")", args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ClearAccounts removes every account together with their share links and
// watch tasks. It returns the number of deleted accounts.
func (s *Store) ClearAccounts(ctx context.Context) (int64, error) {
	return s.ClearAccountsByProvider(ctx, "")
}

// ClearAccountsByProvider removes accounts of one provider (empty = all)
// together with their share links and watch tasks.
func (s *Store) ClearAccountsByProvider(ctx context.Context, providerKey string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	if providerKey == "" {
		for _, q := range []string{"DELETE FROM fetch_links", "DELETE FROM watches", "DELETE FROM accounts"} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return 0, err
			}
		}
	} else {
		key := NormalizeProvider(providerKey)
		idsQuery := "SELECT id FROM accounts WHERE provider = ?"
		for _, child := range []string{
			"DELETE FROM fetch_links WHERE account_id IN (" + idsQuery + ")",
			"DELETE FROM watches WHERE account_id IN (" + idsQuery + ")",
		} {
			if _, err := tx.ExecContext(ctx, child, key); err != nil {
				return 0, err
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM accounts WHERE provider = ?", key); err != nil {
			return 0, err
		}
	}
	var removed int64
	if err := tx.QueryRowContext(ctx, "SELECT changes()").Scan(&removed); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return removed, nil
}

// Upsert inserts or updates by email. It reports whether a row was inserted.
func (s *Store) Upsert(ctx context.Context, a Account, overwrite bool) (bool, error) {
	now := time.Now().Unix()
	existing, err := s.byEmail(ctx, a.Email)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return false, err
	}
	if errors.Is(err, ErrNotFound) {
		if _, err := s.db.ExecContext(ctx,
			`INSERT INTO accounts (email, provider, password_enc, totp_enc, app_password_enc, graph_token_enc,
				graph_client_id_enc, graph_refresh_enc, note, imap_host, imap_port, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			normalizeEmail(a.Email), NormalizeProvider(a.Provider), a.Password, a.TOTPSecret, a.AppPassword, a.GraphToken,
			a.GraphClientID, a.GraphRefreshToken, a.Note, a.IMAPHost, a.IMAPPort, now, now); err != nil {
			return false, err
		}
		return true, nil
	}
	if !overwrite {
		return false, nil
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE accounts SET provider = ?, password_enc = ?, totp_enc = ?, app_password_enc = ?, graph_token_enc = ?,
		 graph_client_id_enc = ?, graph_refresh_enc = ?, note = ?, imap_host = ?, imap_port = ?, updated_at = ?
		 WHERE id = ?`,
		NormalizeProvider(coalesceProvider(a.Provider, existing.Provider)), a.Password, a.TOTPSecret, a.AppPassword,
		coalesce(a.GraphToken, existing.GraphToken), coalesce(a.GraphClientID, existing.GraphClientID),
		coalesce(a.GraphRefreshToken, existing.GraphRefreshToken), coalesce(a.Note, existing.Note),
		coalesce(a.IMAPHost, existing.IMAPHost), a.IMAPPort, now, existing.ID)
	return false, err
}

func (s *Store) byEmail(ctx context.Context, email string) (Account, error) {
	row := s.db.QueryRowContext(ctx, "SELECT "+accountColumns+" FROM accounts WHERE email = ?", normalizeEmail(email))
	a, err := scanAccount(row)
	if errors.Is(err, sql.ErrNoRows) {
		return a, ErrNotFound
	}
	return a, err
}

// MarkFetch records the outcome of a mailbox fetch.
type MarkFetch struct {
	ID      int64
	Status  string
	Error   string
	Subject string
	From    string
	Date    int64
	Seen    bool
}

// SetFetchResult stores the last fetch state for an account.
func (s *Store) SetFetchResult(ctx context.Context, m MarkFetch) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET last_fetch_at = ?, last_fetch_status = ?, last_fetch_error = ?,
			last_fetch_subject = ?, last_fetch_from = ?, last_fetch_date = ? WHERE id = ?`,
		time.Now().Unix(), m.Status, truncate(m.Error, 500), truncate(m.Subject, 300), truncate(m.From, 200), m.Date, m.ID)
	return err
}

// Stats is the dashboard summary.
type Stats struct {
	Total        int `json:"total"`
	WithAppPass  int `json:"withAppPassword"`
	FetchOK      int `json:"fetchOk"`
	FetchFailed  int `json:"fetchFailed"`
	FetchedToday int `json:"fetchedToday"`
	// ByProvider maps a provider key to its account count.
	ByProvider map[string]int `json:"byProvider"`
}

// Stats aggregates counters for the UI header.
func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*),
		COALESCE(SUM(CASE WHEN app_password_enc != '' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN last_fetch_status = 'ok' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN last_fetch_status = 'error' THEN 1 ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN last_fetch_at >= ? THEN 1 ELSE 0 END), 0)
		FROM accounts`, startOfToday()).Scan(&st.Total, &st.WithAppPass, &st.FetchOK, &st.FetchFailed, &st.FetchedToday)
	if err != nil {
		return st, err
	}
	st.ByProvider = map[string]int{}
	rows, err := s.db.QueryContext(ctx, `SELECT provider, COUNT(*) FROM accounts GROUP BY provider`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			key string
			n   int
		)
		if err := rows.Scan(&key, &n); err != nil {
			return st, err
		}
		st.ByProvider[NormalizeProvider(key)] = n
	}
	return st, rows.Err()
}

func startOfToday() int64 {
	now := time.Now()
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
}

func normalizeEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// normalizeProvider validates a provider key, defaulting to Gmail.
// NormalizeProvider validates a provider key, defaulting to Gmail.
func NormalizeProvider(p string) string {
	key := provider.Key(strings.TrimSpace(strings.ToLower(p)))
	if !provider.Valid(key) {
		return string(provider.Gmail)
	}
	return string(key)
}

func coalesceProvider(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func coalesce(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func isUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "constraint failed")
}

// detectDashSep finds the dash separator of a line. The longest run of two or
// more dashes wins (ties go to the first one), so the classic `----` works as
// well as the `---` / `--` variants users often type, while single dashes
// inside an address (first-last@gmx.net) are never mistaken for a separator.
func detectDashSep(line string) string {
	best := ""
	for i := 0; i < len(line); {
		if line[i] != '-' {
			i++
			continue
		}
		j := i
		for j < len(line) && line[j] == '-' {
			j++
		}
		if j-i >= 2 && j-i > len(best) {
			best = line[i:j]
		}
		i = j
	}
	return best
}

// splitImportFields splits one import line into trimmed fields. The separator
// is a run of dashes (`----` preferred, `---` / `--` accepted too) or, when the
// line has no dash separator, a tab, pipe or comma.
func splitImportFields(line string) ([]string, bool) {
	line = strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
	if line == "" || strings.HasPrefix(line, "#") {
		return nil, false
	}
	sep := detectDashSep(line)
	if sep == "" {
		switch {
		case strings.Contains(line, "\t"):
			sep = "\t"
		case strings.Contains(line, "|"):
			sep = "|"
		case strings.Contains(line, ","):
			sep = ","
		default:
			return nil, false
		}
	}
	parts := strings.Split(line, sep)
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts, true
}

// ParseImportLine splits an import line into its credential fields.
func ParseImportLine(line string) (fields []string, ok bool) {
	parts, ok := splitImportFields(line)
	if !ok {
		return nil, false
	}
	for len(parts) < 4 {
		parts = append(parts, "")
	}
	if strings.TrimSpace(parts[0]) == "" {
		return nil, false
	}
	return parts[:4], true
}

// FormatExportLine renders a credential row in the import format.
func FormatExportLine(email, password, totp, appPassword string) string {
	return fmt.Sprintf("%s----%s----%s----%s", email, password, totp, appPassword)
}

// ParseSimpleLine parses the two-field `账号----密码` format used by the
// non-Gmail providers (GMX / mail.com / WEB.DE). Extra trailing fields are
// ignored; the first field must look like an address.
func ParseSimpleLine(line string) (email, password string, ok bool) {
	parts, ok := splitImportFields(line)
	if !ok || len(parts) < 2 {
		return "", "", false
	}
	if parts[0] == "" || !strings.Contains(parts[0], "@") {
		return "", "", false
	}
	if parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}
