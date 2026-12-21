package imapx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"gmailmanager/internal/imapx/imaptest"
	"gmailmanager/internal/provider"
)

// fakeTokenEndpoint serves the Microsoft identity token endpoint, mimicking
// the OAuth refresh_token grant.
func fakeTokenEndpoint(t *testing.T, calls *atomic.Int32, rotated string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		calls.Add(1)
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("client_id") == "" ||
			r.Form.Get("refresh_token") == "" {
			http.Error(w, `{"error":"invalid_request","error_description":"missing fields"}`, http.StatusBadRequest)
			return
		}
		if r.Form.Get("refresh_token") == "revoked" {
			http.Error(w, `{"error":"invalid_grant","error_description":"token expired"}`, http.StatusBadRequest)
			return
		}
		// Personal accounts need the explicit IMAP scope on outlook.office.com;
		// `.default` has no applicable permissions (AADSTS90023).
		scope := r.Form.Get("scope")
		if !strings.Contains(scope, "outlook.office.com/IMAP.AccessAsUser.All") ||
			strings.Contains(scope, ".default") {
			http.Error(w, `{"error":"invalid_request","error_description":"AADSTS90023: No applicable permissions were found for this user."}`, http.StatusBadRequest)
			return
		}
		body := map[string]any{
			"access_token":  "imap-access-token",
			"refresh_token": rotated,
			"expires_in":    3600,
			"token_type":    "Bearer",
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// outlookEnv boots an in-memory IMAP server that accepts XOAUTH2.
func outlookEnv(t *testing.T) (*Fetcher, *imaptest.Server, *atomic.Int32) {
	t.Helper()
	imapSrv, err := imaptest.StartXOAuth2("user@outlook.com", "unused", imaptest.GenericBoxes(),
		&imaptest.XOAuth2{Username: "user@outlook.com", Token: "imap-access-token"})
	if err != nil {
		t.Fatalf("start imap: %v", err)
	}
	t.Cleanup(func() { _ = imapSrv.Close() })

	calls := &atomic.Int32{}
	tokenSrv := fakeTokenEndpoint(t, calls, "")
	f := New(Config{
		Host: imapSrv.Host, Port: imapSrv.Port, Timeout: 10 * time.Second,
		Plaintext: true, GraphTokenURL: tokenSrv.URL,
	})
	return f, imapSrv, calls
}

func oauthCreds() Credentials {
	return Credentials{
		Email: "user@outlook.com", Provider: provider.Outlook,
		OAuthClientID: "client-1", OAuthRefreshToken: "refresh-1",
	}
}

func TestXOAuth2IMAPFetch(t *testing.T) {
	f, _, calls := outlookEnv(t)

	res, err := f.Latest(context.Background(), oauthCreds(), 10, FolderAuto)
	if err != nil {
		t.Fatalf("latest: %v", err)
	}
	if !res.OK {
		t.Fatalf("expected ok, got %q", res.Error)
	}
	if len(res.Messages) != 4 {
		t.Fatalf("expected 4 messages across inbox/spam/trash, got %d", len(res.Messages))
	}
	if calls.Load() != 1 {
		t.Fatalf("token endpoint should be called once, got %d", calls.Load())
	}

	// The access token is cached: a second fetch must not hit the token endpoint.
	if _, err := f.Latest(context.Background(), oauthCreds(), 10, FolderInbox); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("access token should be cached, token endpoint calls = %d", calls.Load())
	}
}

func TestXOAuth2VerifyAndMessage(t *testing.T) {
	f, _, _ := outlookEnv(t)
	cred := oauthCreds()
	if err := f.Verify(context.Background(), cred); err != nil {
		t.Fatalf("verify: %v", err)
	}
	res, err := f.Latest(context.Background(), cred, 10, FolderInbox)
	if err != nil {
		t.Fatal(err)
	}
	var target Summary
	for _, m := range res.Messages {
		if m.Subject == "Ihr Bestätigungscode lautet 483920" {
			target = m
		}
	}
	if target.UID == 0 {
		t.Fatalf("inbox message missing: %+v", res.Messages)
	}
	detail, err := f.MessageRef(context.Background(), cred, target.Mailbox, target.UID, "")
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if detail.Subject != target.Subject {
		t.Errorf("subject = %q", detail.Subject)
	}
	if len(detail.Codes) == 0 || detail.Codes[0] != "483920" {
		t.Errorf("codes = %#v", detail.Codes)
	}
}

func TestXOAuth2BadTokenIsReported(t *testing.T) {
	imapSrv, err := imaptest.StartXOAuth2("user@outlook.com", "unused", imaptest.GenericBoxes(),
		&imaptest.XOAuth2{Username: "user@outlook.com", Token: "imap-access-token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = imapSrv.Close() })

	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"invalid_grant","error_description":"token expired"}`, http.StatusBadRequest)
	}))
	t.Cleanup(tokenSrv.Close)

	f := New(Config{
		Host: imapSrv.Host, Port: imapSrv.Port, Timeout: 10 * time.Second, Plaintext: true,
		GraphTokenURL: tokenSrv.URL,
	})
	if err := f.Verify(context.Background(), oauthCreds()); err == nil {
		t.Fatal("expected an error for a revoked refresh token")
	} else if !strings.Contains(err.Error(), "令牌刷新失败") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestXOAuth2RotatedRefreshTokenIsPersisted(t *testing.T) {
	imapSrv, err := imaptest.StartXOAuth2("user@outlook.com", "unused", imaptest.GenericBoxes(),
		&imaptest.XOAuth2{Username: "user@outlook.com", Token: "imap-access-token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = imapSrv.Close() })

	calls := &atomic.Int32{}
	tokenSrv := fakeTokenEndpoint(t, calls, "refresh-rotated")
	var gotEmail, gotToken string
	f := New(Config{
		Host: imapSrv.Host, Port: imapSrv.Port, Timeout: 10 * time.Second, Plaintext: true,
		GraphTokenURL:  tokenSrv.URL,
		OAuthOnRefresh: func(email, token string) { gotEmail, gotToken = email, token },
	})
	if _, err := f.Latest(context.Background(), oauthCreds(), 5, FolderInbox); err != nil {
		t.Fatal(err)
	}
	if gotEmail != "user@outlook.com" || gotToken != "refresh-rotated" {
		t.Fatalf("rotated refresh token not reported: %q %q", gotEmail, gotToken)
	}
}

func TestXOAuth2ScopeFallback(t *testing.T) {
	// A token endpoint that only accepts the office365 scope (work/school
	// tenants) must still work: the fetcher retries with the second scope.
	imapSrv, err := imaptest.StartXOAuth2("user@outlook.com", "unused", imaptest.GenericBoxes(),
		&imaptest.XOAuth2{Username: "user@outlook.com", Token: "imap-access-token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = imapSrv.Close() })

	var scopes []string
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		scopes = append(scopes, r.Form.Get("scope"))
		if strings.Contains(r.Form.Get("scope"), "office365") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "imap-access-token", "expires_in": 3600,
			})
			return
		}
		http.Error(w, `{"error":"invalid_scope"}`, http.StatusBadRequest)
	}))
	t.Cleanup(tokenSrv.Close)

	f := New(Config{
		Host: imapSrv.Host, Port: imapSrv.Port, Timeout: 10 * time.Second, Plaintext: true,
		GraphTokenURL: tokenSrv.URL,
	})
	if _, err := f.Latest(context.Background(), oauthCreds(), 5, FolderInbox); err != nil {
		t.Fatalf("scope fallback failed: %v", err)
	}
	if len(scopes) != 2 || !strings.Contains(scopes[0], "outlook.office.com") || !strings.Contains(scopes[1], "office365") {
		t.Fatalf("unexpected scope order: %v", scopes)
	}
	if strings.Contains(scopes[0], ".default") || strings.Contains(scopes[1], ".default") {
		t.Fatalf("scopes must be explicit, not .default: %v", scopes)
	}
}

func TestXOAuth2ClientSASL(t *testing.T) {
	c := newXOAuth2Client("user@outlook.com", "tok")
	mech, ir, err := c.Start()
	if err != nil {
		t.Fatal(err)
	}
	if mech != "XOAUTH2" {
		t.Fatalf("mechanism = %q", mech)
	}
	want := "user=user@outlook.com\x01auth=Bearer tok\x01\x01"
	if string(ir) != want {
		t.Fatalf("initial response = %q", string(ir))
	}
	if _, err := c.Next([]byte(`{"status":"invalid_token"}`)); err == nil {
		t.Fatal("challenge should produce an error")
	}
	if _, _, err := newXOAuth2Client("", "tok").Start(); err == nil {
		t.Fatal("missing username should error")
	}
}

func TestOAuthTokenEndpointDefaults(t *testing.T) {
	f := New(Config{})
	if got := f.graphTokenURL(); got != "https://login.microsoftonline.com/consumers/oauth2/v2.0/token" {
		t.Fatalf("default token url = %q", got)
	}
	f2 := New(Config{GraphTenant: "organizations"})
	if got := f2.graphTokenURL(); !strings.Contains(got, "/organizations/oauth2/v2.0/token") {
		t.Fatalf("tenant token url = %q", got)
	}
	f3 := New(Config{GraphTokenURL: "https://example.test/custom/token"})
	if got := f3.graphTokenURL(); got != "https://example.test/custom/token" {
		t.Fatalf("override token url = %q", got)
	}
}

func TestTransientConnErrRetries(t *testing.T) {
	if !transientConnErr(errors.New("imap: connection closed")) {
		t.Fatal("connection closed should be retryable")
	}
	if !transientConnErr(errors.New("read tcp: i/o timeout")) {
		t.Fatal("timeout should be retryable")
	}
	if transientConnErr(errors.New("登录失败：账号或密码不正确")) {
		t.Fatal("bad credentials must not be retried")
	}
}

// TestXOAuth2CacheSurvivesRefreshRotation is the regression test for
// "AADSTS70000 invalid_grant" after the first fetch: Microsoft rotates the
// refresh token on every exchange, and the cache key must not depend on it.
func TestXOAuth2CacheSurvivesRefreshRotation(t *testing.T) {
	imapSrv, err := imaptest.StartXOAuth2("user@outlook.com", "unused", imaptest.GenericBoxes(),
		&imaptest.XOAuth2{Username: "user@outlook.com", Token: "imap-access-token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = imapSrv.Close() })

	var calls atomic.Int32
	var gotTokens []string
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		n := calls.Add(1)
		gotTokens = append(gotTokens, r.Form.Get("refresh_token"))
		// Every exchange rotates the refresh token; re-using an old one is an
		// error, exactly like Microsoft's AADSTS70000.
		if n > 1 && r.Form.Get("refresh_token") == "refresh-1" {
			http.Error(w, `{"error":"invalid_grant","error_description":"AADSTS70000"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "imap-access-token", "refresh_token": "refresh-rotated",
			"expires_in": 3600,
		})
	}))
	t.Cleanup(tokenSrv.Close)

	var saved string
	f := New(Config{
		Host: imapSrv.Host, Port: imapSrv.Port, Timeout: 10 * time.Second, Plaintext: true,
		GraphTokenURL:  tokenSrv.URL,
		OAuthOnRefresh: func(email, token string) { saved = token },
	})

	cred := oauthCreds()
	if _, err := f.Latest(context.Background(), cred, 5, FolderInbox); err != nil {
		t.Fatalf("first fetch: %v", err)
	}
	if saved != "refresh-rotated" {
		t.Fatalf("rotated refresh token not persisted: %q", saved)
	}

	// Second fetch: the caller still holds the OLD refresh token in its
	// credential snapshot (as a request handler would after reading the DB
	// before the rotation was saved). The cache must answer without touching
	// the token endpoint again.
	if _, err := f.Latest(context.Background(), cred, 5, FolderSpam); err != nil {
		t.Fatalf("second fetch with a stale credential snapshot: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("access token should be reused across rotations, token calls = %d (%v)", calls.Load(), gotTokens)
	}
}

// TestXOAuth2ConcurrentFetchRefreshesOnce makes sure parallel fetches never
// exchange the same refresh token twice (the loser would get invalid_grant).
func TestXOAuth2ConcurrentFetchRefreshesOnce(t *testing.T) {
	imapSrv, err := imaptest.StartXOAuth2("user@outlook.com", "unused", imaptest.GenericBoxes(),
		&imaptest.XOAuth2{Username: "user@outlook.com", Token: "imap-access-token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = imapSrv.Close() })

	var calls atomic.Int32
	used := &atomic.Int32{}
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		n := used.Add(1)
		time.Sleep(60 * time.Millisecond)
		calls.Add(1)
		if n > 1 {
			http.Error(w, `{"error":"invalid_grant","error_description":"AADSTS70000: refresh token already used"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "imap-access-token", "refresh_token": "refresh-2", "expires_in": 3600,
		})
	}))
	t.Cleanup(tokenSrv.Close)

	f := New(Config{
		Host: imapSrv.Host, Port: imapSrv.Port, Timeout: 10 * time.Second, Plaintext: true,
		GraphTokenURL: tokenSrv.URL,
	})
	cred := oauthCreds()

	const workers = 4
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			_, err := f.Latest(context.Background(), cred, 5, FolderInbox)
			errs <- err
		}()
	}
	for i := 0; i < workers; i++ {
		if err := <-errs; err != nil {
			t.Errorf("concurrent fetch failed: %v", err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected a single token exchange, got %d", calls.Load())
	}
}

func TestXOAuth2StripsWhitespaceFromToken(t *testing.T) {
	imapSrv, err := imaptest.StartXOAuth2("user@outlook.com", "unused", imaptest.GenericBoxes(),
		&imaptest.XOAuth2{Username: "user@outlook.com", Token: "imap-access-token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = imapSrv.Close() })

	got := make(chan string, 1)
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		select {
		case got <- r.Form.Get("refresh_token"):
		default:
		}
		if strings.ContainsAny(r.Form.Get("refresh_token")+r.Form.Get("client_id"), " \t\n") {
			http.Error(w, `{"error":"invalid_grant","error_description":"whitespace in token"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "imap-access-token", "refresh_token": "r", "expires_in": 3600,
		})
	}))
	t.Cleanup(tokenSrv.Close)

	f := New(Config{
		Host: imapSrv.Host, Port: imapSrv.Port, Timeout: 10 * time.Second, Plaintext: true,
		GraphTokenURL: tokenSrv.URL,
	})
	cred := oauthCreds()
	// A copied token with wrap spaces and newlines must still work.
	cred.OAuthRefreshToken = "ref res h-\n1"
	cred.OAuthClientID = "client- 1"
	if _, err := f.Latest(context.Background(), cred, 5, FolderInbox); err != nil {
		t.Fatalf("whitespace token should be cleaned: %v", err)
	}
	if v := <-got; v != "refresh-1" {
		t.Fatalf("refresh token sent = %q", v)
	}
}
