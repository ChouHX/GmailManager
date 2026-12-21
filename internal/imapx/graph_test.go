package imapx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gmailmanager/internal/provider"
)

// fakeGraph serves a minimal subset of the Microsoft Graph mail API.
func fakeGraph(t *testing.T) *httptest.Server {
	t.Helper()
	type msg struct {
		ID         string
		Subject    string
		From       string
		Date       time.Time
		Body       string
		BodyType   string
		Read       bool
		Attached   bool
		FolderSubj string
	}
	now := time.Now()
	messages := map[string][]msg{
		"inbox": {
			{ID: "id-inbox-2", Subject: "Your code 123456", From: "noreply@bank.com", Date: now.Add(-10 * time.Minute), Body: "<p>Your <b>code</b> is 123456</p>", BodyType: "html", Attached: true},
			{ID: "id-inbox-1", Subject: "Welcome", From: "hi@shop.com", Date: now.Add(-2 * time.Hour), Body: "Welcome aboard", BodyType: "text"},
		},
		"junkemail": {
			{ID: "id-junk-1", Subject: "Spam offer", From: "spam@bad.example", Date: now.Add(-30 * time.Minute), Body: "Buy now", BodyType: "text"},
		},
		"deleteditems": {
			{ID: "id-trash-1", Subject: "Deleted note", From: "old@example.com", Date: now.Add(-48 * time.Hour), Body: "Gone", BodyType: "text"},
		},
	}

	write := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			http.Error(w, `{"error":{"code":"InvalidAuthenticationToken","message":"missing token"}}`, http.StatusUnauthorized)
			return
		}
		if r.Header.Get("Authorization") != "Bearer good-token" {
			http.Error(w, `{"error":{"code":"InvalidAuthenticationToken","message":"bad token"}}`, http.StatusUnauthorized)
			return
		}
		path := r.URL.Path
		switch {
		case path == "/me":
			write(w, map[string]any{"id": "u1", "mail": "user@outlook.com"})
		case strings.HasPrefix(path, "/me/mailFolders/"):
			rest := strings.TrimPrefix(path, "/me/mailFolders/")
			if strings.HasSuffix(rest, "/messages") {
				folder := strings.TrimSuffix(rest, "/messages")
				list := messages[folder]
				out := make([]map[string]any, 0, len(list))
				for _, m := range list {
					out = append(out, map[string]any{
						"id":                m.ID,
						"internetMessageId": "<" + m.ID + "@outlook.com>",
						"subject":           m.Subject,
						"from": map[string]any{
							"emailAddress": map[string]any{"name": "Sender", "address": m.From},
						},
						"toRecipients": []map[string]any{{
							"emailAddress": map[string]any{"name": "", "address": "user@outlook.com"},
						}},
						"receivedDateTime": m.Date.UTC().Format(time.RFC3339),
						"bodyPreview":      m.Body,
						"isRead":           m.Read,
						"hasAttachments":   m.Attached,
					})
				}
				write(w, map[string]any{"value": out})
				return
			}
			http.NotFound(w, r)
		case strings.HasPrefix(path, "/me/messages/"):
			rest := strings.TrimPrefix(path, "/me/messages/")
			if strings.HasSuffix(rest, "/attachments") {
				id := strings.TrimSuffix(rest, "/attachments")
				if id != "id-inbox-2" {
					write(w, map[string]any{"value": []any{}})
					return
				}
				write(w, map[string]any{"value": []map[string]any{{
					"name": "invoice.pdf", "contentType": "application/pdf", "size": 2048,
				}}})
				return
			}
			id := rest
			for folder, list := range messages {
				for _, m := range list {
					if m.ID != id {
						continue
					}
					write(w, map[string]any{
						"id":                m.ID,
						"internetMessageId": "<" + m.ID + "@outlook.com>",
						"subject":           m.Subject,
						"from": map[string]any{
							"emailAddress": map[string]any{"name": "Sender", "address": m.From},
						},
						"toRecipients": []map[string]any{{
							"emailAddress": map[string]any{"name": "", "address": "user@outlook.com"},
						}},
						"receivedDateTime": m.Date.UTC().Format(time.RFC3339),
						"bodyPreview":      m.Body,
						"isRead":           m.Read,
						"hasAttachments":   m.Attached,
						"body":             map[string]any{"contentType": m.BodyType, "content": m.Body},
						"_folder":          folder,
					})
					return
				}
			}
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func graphFetcher(base string) *Fetcher {
	return New(Config{Timeout: 5 * time.Second, GraphBaseURL: base})
}

func TestGraphFolders(t *testing.T) {
	if got := graphFolders(FolderInbox); len(got) != 1 || got[0].id != "inbox" {
		t.Fatalf("inbox folders = %+v", got)
	}
	if got := graphFolders(FolderSpam); len(got) != 1 || got[0].id != "junkemail" {
		t.Fatalf("spam folders = %+v", got)
	}
	if got := graphFolders(FolderTrash); len(got) != 1 || got[0].id != "deleteditems" {
		t.Fatalf("trash folders = %+v", got)
	}
	all := graphFolders(FolderAuto)
	ids := map[string]bool{}
	for _, f := range all {
		ids[f.id] = true
	}
	if len(all) != 3 || !ids["inbox"] || !ids["junkemail"] || !ids["deleteditems"] {
		t.Fatalf("auto folders = %+v", all)
	}
}

func TestGraphLatestMergesInboxJunkAndTrash(t *testing.T) {
	srv := fakeGraph(t)
	f := graphFetcher(srv.URL)

	cred := Credentials{Email: "user@outlook.com", Provider: provider.Outlook, GraphToken: "good-token"}
	res, err := f.Latest(context.Background(), cred, 10, FolderAuto)
	if err != nil {
		t.Fatalf("latest: %v", err)
	}
	if !res.OK {
		t.Fatalf("expected ok, got %q", res.Error)
	}
	if res.Transport != "graph" {
		t.Errorf("transport = %q, want graph", res.Transport)
	}
	if len(res.Messages) != 4 {
		t.Fatalf("expected 4 messages across inbox/junk/trash, got %d: %+v", len(res.Messages), res.Messages)
	}
	// Sorted newest first: inbox(-10m), junk(-30m), inbox(-2h), trash(-48h).
	wantSubjects := []string{"Your code 123456", "Spam offer", "Welcome", "Deleted note"}
	for i, want := range wantSubjects {
		if res.Messages[i].Subject != want {
			t.Errorf("message[%d] = %q, want %q", i, res.Messages[i].Subject, want)
		}
	}
	if res.Messages[0].FolderLabel != "收件箱" || res.Messages[1].FolderLabel != "垃圾邮件" || res.Messages[3].FolderLabel != "已删除" {
		t.Errorf("folder labels wrong: %q %q %q", res.Messages[0].FolderLabel, res.Messages[1].FolderLabel, res.Messages[3].FolderLabel)
	}
	if res.Messages[0].RemoteID != "id-inbox-2" {
		t.Errorf("remoteId missing: %+v", res.Messages[0])
	}
	if res.Messages[0].UID == 0 {
		t.Errorf("uid should be synthesized nonzero")
	}
	if len(res.Messages[0].Codes) == 0 || res.Messages[0].Codes[0] != "123456" {
		t.Errorf("codes = %#v", res.Messages[0].Codes)
	}
}

func TestGraphLatestLimitsAndFolderFilter(t *testing.T) {
	srv := fakeGraph(t)
	f := graphFetcher(srv.URL)
	cred := Credentials{Email: "user@outlook.com", Provider: provider.Outlook, GraphToken: "good-token"}

	res, err := f.Latest(context.Background(), cred, 1, FolderAuto)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Messages) != 1 || res.Messages[0].Subject != "Your code 123456" {
		t.Fatalf("limit=1 should keep the newest: %+v", res.Messages)
	}

	res, err = f.Latest(context.Background(), cred, 10, FolderSpam)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Messages) != 1 || res.Messages[0].FolderLabel != "垃圾邮件" {
		t.Fatalf("spam folder only: %+v", res.Messages)
	}
}

func TestGraphBadTokenAndVerify(t *testing.T) {
	srv := fakeGraph(t)
	f := graphFetcher(srv.URL)

	bad := Credentials{Email: "user@outlook.com", Provider: provider.Outlook, GraphToken: "wrong"}
	if err := f.Verify(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "令牌") {
		t.Fatalf("expected token error, got %v", err)
	}
	res, _ := f.Latest(context.Background(), bad, 5, FolderInbox)
	if res.OK || !strings.Contains(res.Error, "令牌") {
		t.Fatalf("expected token error in result, got %+v", res)
	}

	good := Credentials{Email: "user@outlook.com", Provider: provider.Outlook, GraphToken: "good-token"}
	if err := f.Verify(context.Background(), good); err != nil {
		t.Fatalf("verify should pass: %v", err)
	}
}

func TestGraphMessageDetail(t *testing.T) {
	srv := fakeGraph(t)
	f := graphFetcher(srv.URL)
	cred := Credentials{Email: "user@outlook.com", Provider: provider.Outlook, GraphToken: "good-token"}

	detail, err := f.MessageRef(context.Background(), cred, "inbox", 0, "id-inbox-2")
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if detail.Subject != "Your code 123456" {
		t.Errorf("subject = %q", detail.Subject)
	}
	if !strings.Contains(detail.HTML, "<b>code</b>") {
		t.Errorf("html body = %q", detail.HTML)
	}
	if !strings.Contains(detail.Text, "123456") {
		t.Errorf("text body = %q", detail.Text)
	}
	if len(detail.Codes) == 0 || detail.Codes[0] != "123456" {
		t.Errorf("codes = %#v", detail.Codes)
	}
	if len(detail.Attachments) != 1 || detail.Attachments[0].Filename != "invoice.pdf" {
		t.Errorf("attachments = %+v", detail.Attachments)
	}

	// Missing remote id / token are reported, not silently ignored.
	if _, err := f.MessageRef(context.Background(), cred, "inbox", 0, ""); err == nil {
		t.Fatal("expected error for missing message id")
	}
	noToken := Credentials{Email: "user@outlook.com", Provider: provider.Outlook}
	if _, err := f.MessageRef(context.Background(), noToken, "inbox", 0, "id-inbox-2"); err == nil {
		t.Fatal("expected error without a Graph token")
	}
}

func TestGraphMessagePlainTextBody(t *testing.T) {
	srv := fakeGraph(t)
	f := graphFetcher(srv.URL)
	cred := Credentials{Email: "user@outlook.com", Provider: provider.Outlook, GraphToken: "good-token"}
	detail, err := f.MessageRef(context.Background(), cred, "inbox", 0, "id-inbox-1")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Text != "Welcome aboard" || detail.HTML != "" {
		t.Fatalf("plain text body wrong: text=%q html=%q", detail.Text, detail.HTML)
	}
}

// fakeTokenEndpoint serves the Microsoft identity token endpoint and counts
// how often it is called.
func fakeTokenEndpoint(t *testing.T, calls *int, rotated string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		*calls++
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("client_id") == "" ||
			r.Form.Get("refresh_token") == "" {
			http.Error(w, `{"error":"invalid_request","error_description":"missing fields"}`, http.StatusBadRequest)
			return
		}
		if r.Form.Get("refresh_token") == "revoked" {
			http.Error(w, `{"error":"invalid_grant","error_description":"token expired"}`, http.StatusBadRequest)
			return
		}
		resp := map[string]any{
			"access_token":  "good-token",
			"refresh_token": rotated,
			"expires_in":    3600,
			"token_type":    "Bearer",
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGraphRefreshFlowWithClientIDAndRefreshToken(t *testing.T) {
	graph := fakeGraph(t)
	calls := 0
	tokenSrv := fakeTokenEndpoint(t, &calls, "")
	f := New(Config{Timeout: 5 * time.Second, GraphBaseURL: graph.URL, GraphTokenURL: tokenSrv.URL})

	cred := Credentials{
		Email: "user@outlook.com", Provider: provider.Outlook,
		GraphClientID: "client-1", GraphRefreshToken: "refresh-1",
	}
	res, err := f.Latest(context.Background(), cred, 10, FolderAuto)
	if err != nil {
		t.Fatalf("latest: %v", err)
	}
	if !res.OK || len(res.Messages) != 4 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if calls != 1 {
		t.Fatalf("token endpoint should be called once, got %d", calls)
	}

	// The access token is cached: a second call must not hit the token endpoint.
	if _, err := f.Latest(context.Background(), cred, 10, FolderInbox); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("access token should be cached, token endpoint calls = %d", calls)
	}

	// A revoked refresh token surfaces a readable error.
	bad := cred
	bad.GraphRefreshToken = "revoked"
	if err := f.Verify(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "令牌刷新失败") {
		t.Fatalf("expected refresh error, got %v", err)
	}
}

func TestGraphRefreshRotationIsPersisted(t *testing.T) {
	graph := fakeGraph(t)
	calls := 0
	tokenSrv := fakeTokenEndpoint(t, &calls, "refresh-rotated")
	var gotEmail, gotToken string
	f := New(Config{
		Timeout: 5 * time.Second, GraphBaseURL: graph.URL, GraphTokenURL: tokenSrv.URL,
		GraphOnRefresh: func(email, token string) { gotEmail, gotToken = email, token },
	})
	cred := Credentials{
		Email: "user@outlook.com", Provider: provider.Outlook,
		GraphClientID: "client-1", GraphRefreshToken: "refresh-1",
	}
	if _, err := f.Latest(context.Background(), cred, 5, FolderInbox); err != nil {
		t.Fatal(err)
	}
	if gotEmail != "user@outlook.com" || gotToken != "refresh-rotated" {
		t.Fatalf("rotated refresh token not reported: %q %q", gotEmail, gotToken)
	}
}

func TestGraphStaticTokenStillWorks(t *testing.T) {
	graph := fakeGraph(t)
	calls := 0
	tokenSrv := fakeTokenEndpoint(t, &calls, "")
	f := New(Config{Timeout: 5 * time.Second, GraphBaseURL: graph.URL, GraphTokenURL: tokenSrv.URL})
	cred := Credentials{Email: "user@outlook.com", Provider: provider.Outlook, GraphToken: "good-token"}
	if _, err := f.Latest(context.Background(), cred, 5, FolderInbox); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("static token must not touch the token endpoint, got %d calls", calls)
	}
}

func TestGraphTokenEndpointDefaults(t *testing.T) {
	f := New(Config{})
	if got := f.graphTokenURL(); !strings.HasPrefix(got, "https://login.microsoftonline.com/") ||
		!strings.HasSuffix(got, "/oauth2/v2.0/token") || !strings.Contains(got, "/common/") {
		t.Fatalf("default token url = %q", got)
	}
	f2 := New(Config{GraphTenant: "consumers"})
	if got := f2.graphTokenURL(); !strings.Contains(got, "/consumers/oauth2/v2.0/token") {
		t.Fatalf("tenant token url = %q", got)
	}
	f3 := New(Config{GraphTokenURL: "https://example.test/custom/token"})
	if got := f3.graphTokenURL(); got != "https://example.test/custom/token" {
		t.Fatalf("override token url = %q", got)
	}
}
