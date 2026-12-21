package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gmailmanager/internal/config"
	"gmailmanager/internal/imapx"
	"gmailmanager/internal/imapx/imaptest"
	"gmailmanager/internal/provider"
	"gmailmanager/internal/secret"
	"gmailmanager/internal/store"
)

// TestProviderImportExport covers the `账号----密码` layout used by GMX /
// mail.com / web.de, and the mixed export that keeps Gmail rows intact.
func TestProviderImportExport(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	content := strings.Join([]string{
		"someone@gmx.net----gmxpass",
		"someone@gmx.us----gmxus!pass",
		"someone@mail.com----mailpass",
		"someone@web.de----webdepass",
		"someone@gmail.com----mainpass----JBSWY3DPEHPK3PXP----apppass",
		"# comment line",
		"not-a-line",
	}, "\n")
	code, body := e.do(t, "POST", "/api/accounts/import", map[string]any{
		"content": content, "overwrite": false,
	})
	if code != 200 {
		t.Fatalf("import: %d %s", code, body)
	}
	var res struct {
		Created, Updated, Skipped, Failed int
		Rows                              []struct {
			Email    string `json:"email"`
			Provider string `json:"provider"`
			Status   string `json:"status"`
			Message  string `json:"message"`
		}
	}
	_ = json.Unmarshal(body, &res)
	if res.Created != 5 || res.Failed != 1 {
		t.Fatalf("import summary: %s", body)
	}

	wantProviders := map[string]string{
		"someone@gmx.net":   "gmx",
		"someone@gmx.us":    "gmx",
		"someone@mail.com":  "mailcom",
		"someone@web.de":    "webde",
		"someone@gmail.com": "gmail",
	}
	for _, row := range res.Rows {
		if want, ok := wantProviders[row.Email]; ok && row.Provider != want {
			t.Errorf("%s provider = %q, want %q", row.Email, row.Provider, want)
		}
	}

	// Per-provider listing (the account page tabs).
	code, body = e.do(t, "GET", "/api/accounts?page=1&pageSize=10&provider=gmx", nil)
	if code != 200 {
		t.Fatalf("list gmx: %d %s", code, body)
	}
	var page struct {
		Total int `json:"total"`
		Items []struct {
			Email    string `json:"email"`
			Provider string `json:"provider"`
		} `json:"items"`
	}
	_ = json.Unmarshal(body, &page)
	if page.Total != 2 {
		t.Fatalf("gmx total = %d: %s", page.Total, body)
	}
	for _, it := range page.Items {
		if it.Provider != "gmx" {
			t.Errorf("unexpected provider %q in gmx tab", it.Provider)
		}
	}

	// Provider catalogue exposes counts.
	code, body = e.do(t, "GET", "/api/providers", nil)
	if code != 200 {
		t.Fatalf("providers: %d %s", code, body)
	}
	var cat struct {
		Items []struct {
			Key   string `json:"key"`
			Count int    `json:"count"`
		} `json:"items"`
	}
	_ = json.Unmarshal(body, &cat)
	counts := map[string]int{}
	for _, it := range cat.Items {
		counts[it.Key] = it.Count
	}
	if counts["gmx"] != 2 || counts["mailcom"] != 1 || counts["webde"] != 1 || counts["gmail"] != 1 {
		t.Fatalf("provider counts = %#v (%s)", counts, body)
	}

	// Export: non-Gmail rows carry the account password, Gmail keeps 4 columns.
	code, body = e.do(t, "GET", "/api/accounts/export", nil)
	if code != 200 {
		t.Fatalf("export: %d %s", code, body)
	}
	text := string(body)
	for _, want := range []string{
		"someone@gmx.net----gmxpass",
		"someone@gmx.us----gmxus!pass",
		"someone@mail.com----mailpass",
		"someone@web.de----webdepass",
		"someone@gmail.com----mainpass----JBSWY3DPEHPK3PXP----apppass",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("export missing %q:\n%s", want, text)
		}
	}
	// A re-import of the export must not fail.
	code, body = e.do(t, "POST", "/api/accounts/import", map[string]any{"content": text, "overwrite": true})
	_ = json.Unmarshal(body, &res)
	if code != 200 || res.Failed != 0 || res.Updated != 5 {
		t.Fatalf("round trip import: %d %s", code, body)
	}
}

// TestImportForcedProvider makes sure the tab's provider wins over detection
// and that the expected column layout is enforced.
func TestImportForcedProvider(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	code, body := e.do(t, "POST", "/api/accounts/import", map[string]any{
		"content": "unusual-domain@example.org----secret", "provider": "mailcom",
	})
	if code != 200 {
		t.Fatalf("import: %d %s", code, body)
	}
	var res struct {
		Created int `json:"created"`
		Rows    []struct {
			Provider string `json:"provider"`
		} `json:"rows"`
	}
	_ = json.Unmarshal(body, &res)
	if res.Created != 1 || res.Rows[0].Provider != "mailcom" {
		t.Fatalf("forced provider ignored: %s", body)
	}

	// Gmail tab accepts a two-column row but flags the missing app password.
	code, body = e.do(t, "POST", "/api/accounts/import", map[string]any{
		"content": "other@gmail.com----onlypass", "provider": "gmail",
	})
	if code != 200 {
		t.Fatalf("import: %d %s", code, body)
	}
	var gmailRes struct {
		Created int `json:"created"`
		Rows    []struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		} `json:"rows"`
	}
	_ = json.Unmarshal(body, &gmailRes)
	if gmailRes.Created != 1 || !strings.Contains(gmailRes.Rows[0].Message, "缺少应用专用密码") {
		t.Fatalf("gmail two-column import should be flagged: %s", body)
	}

	// Unknown domain without a forced provider is kept as a Gmail row and
	// flagged, so nothing is silently dropped.
	code, body = e.do(t, "POST", "/api/accounts/import", map[string]any{
		"content": "mystery@example.org----pw",
	})
	var unk struct {
		Created int `json:"created"`
		Rows    []struct {
			Provider string `json:"provider"`
			Message  string `json:"message"`
		} `json:"rows"`
	}
	_ = json.Unmarshal(body, &unk)
	if code != 200 || unk.Created != 1 || unk.Rows[0].Provider != "gmail" {
		t.Fatalf("unknown domain should import as gmail: %d %s", code, body)
	}
	if !strings.Contains(unk.Rows[0].Message, "缺少应用专用密码") {
		t.Fatalf("missing app password should be flagged: %s", body)
	}
}

// TestProviderAccountFetch proves that a GMX account logs in with its account
// password (not the app password column) against a German-style server.
func TestProviderAccountFetch(t *testing.T) {
	imapSrv, err := imaptest.Start("someone@gmx.net", "gmxpass", imaptest.GenericBoxes())
	if err != nil {
		t.Fatalf("start imap: %v", err)
	}
	t.Cleanup(func() { _ = imapSrv.Close() })

	e := newProviderIMAPEnv(t, imapSrv)
	e.login(t)

	code, body := e.do(t, "POST", "/api/accounts", map[string]any{
		"email": "someone@gmx.net", "password": "gmxpass", "provider": "gmx",
		"imapHost": imapSrv.Host, "imapPort": imapSrv.Port,
	})
	if code != 201 {
		t.Fatalf("create: %d %s", code, body)
	}

	code, body = e.do(t, "GET", "/api/fetch/1?limit=10", nil)
	if code != 200 {
		t.Fatalf("fetch: %d %s", code, body)
	}
	var res imapx.FetchResult
	_ = json.Unmarshal(body, &res)
	if !res.OK {
		t.Fatalf("fetch failed: %s", body)
	}
	if res.Provider != "gmx" {
		t.Errorf("provider = %q", res.Provider)
	}
	if len(res.Messages) != 4 {
		t.Fatalf("expected 4 messages, got %d: %s", len(res.Messages), body)
	}
	labels := map[string]bool{}
	for _, m := range res.Messages {
		labels[m.FolderLabel] = true
	}
	for _, want := range []string{"收件箱", "垃圾邮件", "已删除"} {
		if !labels[want] {
			t.Errorf("missing folder %q in %s", want, body)
		}
	}

	// Verify endpoint uses the same credentials.
	code, body = e.do(t, "POST", "/api/accounts/1/verify", nil)
	if code != 200 {
		t.Fatalf("verify: %d %s", code, body)
	}
	var vres struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &vres)
	if !vres.OK {
		t.Fatalf("verify failed: %s", body)
	}

	// The fetched code is exposed to the UI.
	code, body = e.do(t, "GET", "/api/fetch/1?limit=10&folder=inbox", nil)
	_ = json.Unmarshal(body, &res)
	found := false
	for _, m := range res.Messages {
		for _, c := range m.Codes {
			if c == "483920" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("verification code not extracted: %s", body)
	}
}

// TestProviderAccountRequiresPassword checks provider-specific validation.
func TestProviderAccountRequiresPassword(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	code, body := e.do(t, "POST", "/api/accounts", map[string]any{
		"email": "someone@gmx.net", "provider": "gmx",
	})
	if code != 400 || !strings.Contains(string(body), "请填写账号密码") {
		t.Fatalf("gmx without password: %d %s", code, body)
	}

	code, body = e.do(t, "POST", "/api/accounts", map[string]any{
		"email": "someone@gmail.com", "provider": "gmail", "password": "pw",
	})
	if code != 400 || !strings.Contains(string(body), "请填写应用专用密码") {
		t.Fatalf("gmail without app password: %d %s", code, body)
	}

	// Detection from the domain, no explicit provider.
	code, body = e.do(t, "POST", "/api/accounts", map[string]any{
		"email": "someone@mail.com", "password": "pw",
	})
	if code != 201 {
		t.Fatalf("mail.com detected create: %d %s", code, body)
	}
	acc, err := e.store.Get(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if provider.Key(acc.Provider) != provider.MailCom {
		t.Fatalf("stored provider = %q", acc.Provider)
	}
}

// newProviderIMAPEnv boots the API against an already started IMAP server,
// reusing the same configuration as newIMAPEnv but without fixed accounts.
func newProviderIMAPEnv(t *testing.T, imapSrv *imaptest.Server) *testEnv {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Config{
		Addr:             ":0",
		DataDir:          dir,
		DBPath:           filepath.Join(dir, "test.db"),
		AdminUser:        "admin",
		AdminPassword:    "secret-pass",
		SessionTTL:       time.Hour,
		IMAPHost:         imapSrv.Host,
		IMAPPort:         imapSrv.Port,
		FetchConcurrency: 3,
		FetchTimeout:     10 * time.Second,
		FetchLimit:       10,
		PlaintextIMAP:    true,
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	box, err := secret.New("test-secret", dir)
	if err != nil {
		t.Fatal(err)
	}
	apiServer := New(cfg, st, box, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("spa"))
	}), BuildInfo{Version: "test", Commit: "test"})
	srv := httptestServer(t, apiServer.Handler())
	return &testEnv{srv: srv, client: newClient(newJar()), store: st, cfg: cfg}
}

// TestRevealSecret proves the copy buttons can obtain the plaintext credential
// (list responses only carry masks).
func TestRevealSecret(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	code, body := e.do(t, "POST", "/api/accounts/import", map[string]any{
		"content": "someone@gmx.net----gmxpass\nsomeone@gmail.com----pw----SECRET----apppass",
	})
	if code != 200 {
		t.Fatalf("import: %d %s", code, body)
	}

	// List responses are masked.
	_, body = e.do(t, "GET", "/api/accounts?page=1&pageSize=10", nil)
	if strings.Contains(string(body), "gmxpass") || strings.Contains(string(body), "apppass") {
		t.Fatalf("list leaked a secret: %s", body)
	}

	var page struct {
		Items []struct {
			ID       int64  `json:"id"`
			Email    string `json:"email"`
			Provider string `json:"provider"`
		} `json:"items"`
	}
	_ = json.Unmarshal(body, &page)
	for _, it := range page.Items {
		code, body = e.do(t, "GET", "/api/accounts/"+strconv.FormatInt(it.ID, 10)+"/secret", nil)
		if code != 200 {
			t.Fatalf("secret: %d %s", code, body)
		}
		var sec struct {
			Primary string `json:"primary"`
		}
		_ = json.Unmarshal(body, &sec)
		want := "gmxpass"
		if it.Provider == "gmail" {
			want = "apppass"
		}
		if sec.Primary != want {
			t.Errorf("%s primary = %q, want %q", it.Email, sec.Primary, want)
		}
	}
}

// TestBulkNotes covers the batch 备注 feature: import-time note and the
// selection-based / provider-wide note endpoints.
func TestBulkNotes(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	// 1) Import with a batch note.
	code, body := e.do(t, "POST", "/api/accounts/import", map[string]any{
		"content": "a@gmx.net----p1\nb@gmx.us----p2\nc@mail.com----p3",
		"note":    "2026-01 批次",
	})
	if code != 200 {
		t.Fatalf("import: %d %s", code, body)
	}
	var page struct {
		Items []struct {
			ID    int64  `json:"id"`
			Email string `json:"email"`
			Note  string `json:"note"`
		} `json:"items"`
	}
	_, body = e.do(t, "GET", "/api/accounts?page=1&pageSize=10", nil)
	_ = json.Unmarshal(body, &page)
	if len(page.Items) != 3 {
		t.Fatalf("expected 3 accounts: %s", body)
	}
	for _, it := range page.Items {
		if it.Note != "2026-01 批次" {
			t.Errorf("%s note = %q, want the batch note", it.Email, it.Note)
		}
	}

	// 2) Batch note on an explicit selection (list is newest-first).
	byEmail := map[string]int64{}
	for _, it := range page.Items {
		byEmail[it.Email] = it.ID
	}
	ids := []int64{byEmail["a@gmx.net"], byEmail["b@gmx.us"]}
	code, body = e.do(t, "POST", "/api/accounts/notes", map[string]any{"ids": ids, "note": "  重点号  "})
	if code != 200 {
		t.Fatalf("notes: %d %s", code, body)
	}
	var res struct {
		Updated int64 `json:"updated"`
	}
	_ = json.Unmarshal(body, &res)
	if res.Updated != 2 {
		t.Fatalf("updated = %d, want 2: %s", res.Updated, body)
	}

	_, body = e.do(t, "GET", "/api/accounts?page=1&pageSize=10", nil)
	_ = json.Unmarshal(body, &page)
	for _, it := range page.Items {
		want := "重点号"
		if it.Email == "c@mail.com" {
			want = "2026-01 批次"
		}
		if it.Note != want {
			t.Errorf("%s note = %q, want %q", it.Email, it.Note, want)
		}
	}

	// 3) Provider-wide note (the "select whole tab" case).
	code, body = e.do(t, "POST", "/api/accounts/notes", map[string]any{
		"provider": "gmx", "note": "GMX 专用",
	})
	_ = json.Unmarshal(body, &res)
	if code != 200 || res.Updated != 2 {
		t.Fatalf("provider notes: %d %s", code, body)
	}

	// 4) Empty note clears it.
	code, body = e.do(t, "POST", "/api/accounts/notes", map[string]any{"provider": "gmx", "note": "   "})
	_ = json.Unmarshal(body, &res)
	if code != 200 || res.Updated != 2 {
		t.Fatalf("clear notes: %d %s", code, body)
	}
	_, body = e.do(t, "GET", "/api/accounts?page=1&pageSize=10&provider=gmx", nil)
	_ = json.Unmarshal(body, &page)
	for _, it := range page.Items {
		if it.Note != "" {
			t.Errorf("%s note = %q, want empty", it.Email, it.Note)
		}
	}

	// 5) No selection and no provider is rejected.
	if code, _ := e.do(t, "POST", "/api/accounts/notes", map[string]any{"note": "x"}); code != 400 {
		t.Fatalf("empty target should be 400, got %d", code)
	}

	// 6) Overlong note is rejected.
	long := strings.Repeat("备", 501)
	if code, _ := e.do(t, "POST", "/api/accounts/notes", map[string]any{"ids": ids, "note": long}); code != 400 {
		t.Fatalf("overlong note should be 400, got %d", code)
	}
}

// TestOutlookGraphAccount covers the Outlook tab: create with a Graph token,
// masked token in the list, and the token never leaked by list endpoints.
func TestOutlookGraphAccount(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	code, body := e.do(t, "POST", "/api/accounts", map[string]string{
		"email": "someone@outlook.com", "provider": "outlook", "graphToken": "graph-token-123",
	})
	if code != 201 {
		t.Fatalf("create outlook account: %d %s", code, body)
	}
	// Outlook without any credential is rejected.
	code, body = e.do(t, "POST", "/api/accounts", map[string]string{
		"email": "other@outlook.com", "provider": "outlook",
	})
	if code != 400 {
		t.Fatalf("expected 400 without credentials: %d %s", code, body)
	}
	// Outlook IMAP account with account password still works.
	code, body = e.do(t, "POST", "/api/accounts", map[string]string{
		"email": "imap@outlook.com", "provider": "outlook", "password": "accpass",
	})
	if code != 201 {
		t.Fatalf("create outlook imap account: %d %s", code, body)
	}

	// Provider catalogue lists the Outlook tab.
	code, body = e.do(t, "GET", "/api/providers", nil)
	if code != 200 {
		t.Fatalf("providers: %d %s", code, body)
	}
	if !strings.Contains(string(body), `"key":"outlook"`) {
		t.Fatalf("outlook missing from provider catalogue: %s", body)
	}

	// List: graph token masked, flag present.
	code, body = e.do(t, "GET", "/api/accounts?page=1&pageSize=10&provider=outlook", nil)
	if code != 200 {
		t.Fatalf("list: %d %s", code, body)
	}
	if strings.Contains(string(body), "graph-token-123") {
		t.Fatalf("graph token leaked in list: %s", body)
	}
	var page struct {
		Total int `json:"total"`
		Items []struct {
			Email         string `json:"email"`
			Provider      string `json:"provider"`
			HasGraphToken bool   `json:"hasGraphToken"`
			GraphToken    string `json:"graphToken"`
		} `json:"items"`
	}
	_ = json.Unmarshal(body, &page)
	if page.Total != 2 {
		t.Fatalf("outlook tab total = %d: %s", page.Total, body)
	}
	for _, it := range page.Items {
		if it.Email == "someone@outlook.com" && (!it.HasGraphToken || it.GraphToken != mask) {
			t.Fatalf("expected masked graph token: %+v", it)
		}
	}

	// The secret endpoint exposes the plaintext token (logged reveal).
	code, body = e.do(t, "GET", "/api/accounts/1/secret", nil)
	if code != 200 || !strings.Contains(string(body), "graph-token-123") {
		t.Fatalf("secret: %d %s", code, body)
	}

	// Updating with the mask keeps the stored token; verify still fails against
	// the (unreachable) Graph endpoint rather than complaining about missing auth.
	code, body = e.do(t, "PUT", "/api/accounts/1", map[string]any{
		"email": "someone@outlook.com", "provider": "outlook", "graphToken": mask,
		"password": mask, "totpSecret": "", "note": "", "imapHost": "", "imapPort": 0,
	})
	if code != 200 {
		t.Fatalf("update: %d %s", code, body)
	}
	code, body = e.do(t, "GET", "/api/accounts/1/secret", nil)
	if code != 200 || !strings.Contains(string(body), "graph-token-123") {
		t.Fatalf("mask update wiped the token: %d %s", code, body)
	}
}

// TestOutlookImportDetectsProvider makes sure outlook.com / hotmail.com rows
// land in the Outlook tab on import and export round-trips.
func TestOutlookImportDetectsProvider(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	code, body := e.do(t, "POST", "/api/accounts/import", map[string]any{
		"content": "one@outlook.com----pass1\ntwo@hotmail.com----pass2",
	})
	if code != 200 {
		t.Fatalf("import: %d %s", code, body)
	}
	var res struct {
		Created int `json:"created"`
		Rows    []struct {
			Email    string `json:"email"`
			Provider string `json:"provider"`
		} `json:"rows"`
	}
	_ = json.Unmarshal(body, &res)
	if res.Created != 2 {
		t.Fatalf("import summary: %s", body)
	}
	for _, r := range res.Rows {
		if r.Provider != "outlook" {
			t.Errorf("%s provider = %q, want outlook", r.Email, r.Provider)
		}
	}

	code, body = e.do(t, "GET", "/api/accounts/export", nil)
	if code != 200 {
		t.Fatalf("export: %d %s", code, body)
	}
	if !strings.Contains(string(body), "one@outlook.com----pass1") {
		t.Errorf("export = %s", body)
	}
}

// TestOutlookOAuthCredentialFormat covers the Outlook row layout
// 邮箱----密码----ClientID----RefreshToken on import/export and via the API.
func TestOutlookOAuthCredentialFormat(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	content := strings.Join([]string{
		"alice@outlook.com----accpass----client-aaa----refresh-aaa",
		"bob@hotmail.com----accpass----client-bbb----refresh-bbb",
		"plain@outlook.com----onlypass",
	}, "\n")
	code, body := e.do(t, "POST", "/api/accounts/import", map[string]any{"content": content})
	if code != 200 {
		t.Fatalf("import: %d %s", code, body)
	}
	var res struct {
		Created int `json:"created"`
		Failed  int `json:"failed"`
		Rows    []struct {
			Email    string `json:"email"`
			Provider string `json:"provider"`
			Status   string `json:"status"`
			Message  string `json:"message"`
		} `json:"rows"`
	}
	_ = json.Unmarshal(body, &res)
	if res.Created != 3 || res.Failed != 0 {
		t.Fatalf("import summary: %s", body)
	}
	for _, r := range res.Rows {
		if r.Provider != "outlook" {
			t.Errorf("%s provider = %q, want outlook", r.Email, r.Provider)
		}
	}

	// List: the OAuth pair is masked, flags expose that it is configured.
	code, body = e.do(t, "GET", "/api/accounts?page=1&pageSize=10&provider=outlook", nil)
	if code != 200 {
		t.Fatalf("list: %d %s", code, body)
	}
	if strings.Contains(string(body), "refresh-aaa") || strings.Contains(string(body), "client-aaa") {
		t.Fatalf("credentials leaked in list: %s", body)
	}
	var page struct {
		Items []struct {
			Email         string `json:"email"`
			GraphClientID string `json:"graphClientId"`
			HasGraphToken bool   `json:"hasGraphToken"`
			HasGraphRefr  bool   `json:"hasGraphRefreshToken"`
		} `json:"items"`
	}
	_ = json.Unmarshal(body, &page)
	for _, it := range page.Items {
		if it.Email == "alice@outlook.com" && (!it.HasGraphRefr || it.GraphClientID != mask) {
			t.Fatalf("oauth pair should be flagged and masked: %+v", it)
		}
		if it.Email == "plain@outlook.com" && it.HasGraphRefr {
			t.Fatalf("two-column account should not report OAuth: %+v", it)
		}
	}

	// Export writes the four-column Outlook layout back.
	code, body = e.do(t, "GET", "/api/accounts/export", nil)
	if code != 200 {
		t.Fatalf("export: %d %s", code, body)
	}
	text := string(body)
	if !strings.Contains(text, "alice@outlook.com----accpass----client-aaa----refresh-aaa") {
		t.Errorf("export missing oauth row:\n%s", text)
	}
	if !strings.Contains(text, "plain@outlook.com----onlypass") {
		t.Errorf("export missing plain row:\n%s", text)
	}
	// Re-import of the export must round-trip.
	code, body = e.do(t, "POST", "/api/accounts/import", map[string]any{"content": text, "overwrite": true})
	_ = json.Unmarshal(body, &res)
	if code != 200 || res.Failed != 0 || res.Created != 0 {
		t.Fatalf("round-trip import: %d %s", code, body)
	}
}

// TestOutlookOAuthAccountViaAPI checks create/update/masking of the OAuth pair.
func TestOutlookOAuthAccountViaAPI(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	// Client ID without refresh token is not a usable credential.
	code, body := e.do(t, "POST", "/api/accounts", map[string]string{
		"email": "half@outlook.com", "provider": "outlook", "graphClientId": "client-only",
	})
	if code != 400 {
		t.Fatalf("expected 400 for incomplete oauth pair: %d %s", code, body)
	}

	code, body = e.do(t, "POST", "/api/accounts", map[string]string{
		"email": "oauth@outlook.com", "provider": "outlook",
		"graphClientId": "client-xyz", "graphRefreshToken": "refresh-xyz",
	})
	if code != 201 {
		t.Fatalf("create oauth account: %d %s", code, body)
	}

	code, body = e.do(t, "GET", "/api/accounts/1/secret", nil)
	if code != 200 || !strings.Contains(string(body), "refresh-xyz") {
		t.Fatalf("secret: %d %s", code, body)
	}

	// Masked update keeps both values.
	code, body = e.do(t, "PUT", "/api/accounts/1", map[string]any{
		"email": "oauth@outlook.com", "provider": "outlook",
		"graphClientId": mask, "graphRefreshToken": mask,
		"password": "", "totpSecret": "", "note": "", "imapHost": "", "imapPort": 0,
	})
	if code != 200 {
		t.Fatalf("update: %d %s", code, body)
	}
	code, body = e.do(t, "GET", "/api/accounts/1/secret", nil)
	if code != 200 || !strings.Contains(string(body), "client-xyz") || !strings.Contains(string(body), "refresh-xyz") {
		t.Fatalf("mask update wiped oauth pair: %d %s", code, body)
	}
}

// TestImportDashSeparatorVariants covers lines typed with `---` / `--`
// instead of the canonical four dashes.
func TestImportDashSeparatorVariants(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	content := strings.Join([]string{
		"zachary.sims8465@gmx.us---aF^VEqpLIdm@*E",
		"other@gmx.net--anotherPass1",
		"third@mail.com----thirdPass",
	}, "\n")
	code, body := e.do(t, "POST", "/api/accounts/import", map[string]any{"content": content})
	if code != 200 {
		t.Fatalf("import: %d %s", code, body)
	}
	var res struct {
		Created int `json:"created"`
		Failed  int `json:"failed"`
		Rows    []struct {
			Email    string `json:"email"`
			Provider string `json:"provider"`
			Status   string `json:"status"`
			Message  string `json:"message"`
		} `json:"rows"`
	}
	_ = json.Unmarshal(body, &res)
	if res.Created != 3 || res.Failed != 0 {
		t.Fatalf("import summary: %s", body)
	}
	for _, r := range res.Rows {
		if r.Provider != "gmx" && r.Provider != "mailcom" {
			t.Errorf("%s provider = %q", r.Email, r.Provider)
		}
	}

	// The stored password must not keep the separator.
	code, body = e.do(t, "GET", "/api/accounts/1/secret", nil)
	if code != 200 {
		t.Fatalf("secret: %d %s", code, body)
	}
	var sec struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	_ = json.Unmarshal(body, &sec)
	if sec.Email != "zachary.sims8465@gmx.us" || sec.Password != "aF^VEqpLIdm@*E" {
		t.Fatalf("unexpected stored credentials: %s", body)
	}
}

// TestImportForcedProviderDashVariant checks the GMX tab with a three-dash row.
func TestImportForcedProviderDashVariant(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	code, body := e.do(t, "POST", "/api/accounts/import", map[string]any{
		"content": "zachary.sims8465@gmx.us---aF^VEqpLIdm@*E", "provider": "gmx",
	})
	if code != 200 {
		t.Fatalf("import: %d %s", code, body)
	}
	var res struct {
		Created int `json:"created"`
		Failed  int `json:"failed"`
	}
	_ = json.Unmarshal(body, &res)
	if res.Created != 1 || res.Failed != 0 {
		t.Fatalf("three-dash row rejected in forced provider: %s", body)
	}
}
