package imapx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// defaultGraphBase is the Microsoft Graph v1.0 endpoint.
const defaultGraphBase = "https://graph.microsoft.com/v1.0"

// graphFolder pairs a Graph well-known folder id with its UI label.
type graphFolder struct {
	id    string
	label string
}

// graphFolders maps the API folder key to Graph well-known folder names.
func graphFolders(folder string) []graphFolder {
	inbox := graphFolder{"inbox", "收件箱"}
	junk := graphFolder{"junkemail", "垃圾邮件"}
	trash := graphFolder{"deleteditems", "已删除"}
	switch strings.ToLower(folder) {
	case FolderInbox:
		return []graphFolder{inbox}
	case FolderSpam:
		return []graphFolder{junk}
	case FolderTrash:
		return []graphFolder{trash}
	default:
		return []graphFolder{inbox, junk, trash}
	}
}

func (f *Fetcher) graphBase() string {
	if b := strings.TrimSpace(f.cfg.GraphBaseURL); b != "" {
		return strings.TrimRight(b, "/")
	}
	return defaultGraphBase
}

// defaultGraphTokenURL is the Microsoft identity token endpoint base.
const defaultGraphTokenURL = "https://login.microsoftonline.com"

// graphTenant returns the configured tenant. Personal Microsoft accounts live
// in the "consumers" tenant: the "common" / "organizations" endpoints reject
// them or drop the IMAP permissions.
func (f *Fetcher) graphTenant() string {
	if t := strings.TrimSpace(f.cfg.GraphTenant); t != "" {
		return t
	}
	return "consumers"
}

// graphTokenURL returns the OAuth2 token endpoint. A configured URL with a
// path (e.g. a test server) is used verbatim; a bare host gets the standard
// /{tenant}/oauth2/v2.0/token suffix appended.
func (f *Fetcher) graphTokenURL() string {
	base := strings.TrimRight(strings.TrimSpace(f.cfg.GraphTokenURL), "/")
	if base != "" {
		if u, err := url.Parse(base); err == nil && strings.Trim(u.Path, "/") != "" {
			return base
		}
	} else {
		base = defaultGraphTokenURL
	}
	return base + "/" + f.graphTenant() + "/oauth2/v2.0/token"
}

// tokenCacheEntry is a cached access token with its expiry.
type tokenCacheEntry struct {
	token  string
	expiry time.Time
}

// imapScopes are the OAuth scopes requested for IMAP XOAUTH2. Explicit
// delegated scopes are required: `.default` has no applicable permissions for
// personal Microsoft accounts and fails with AADSTS90023. Personal accounts
// (outlook.com / hotmail.com) live on outlook.office.com, work/school tenants
// on outlook.office365.com (tried as a fallback).
var imapScopes = []string{
	"https://outlook.office.com/IMAP.AccessAsUser.All offline_access",
	"https://outlook.office365.com/IMAP.AccessAsUser.All offline_access",
}

// scopeRetryable reports whether a token endpoint error means the scope is not
// valid for this app/account, so the next scope can be tried. Besides
// invalid_scope, Microsoft answers AADSTS90023 ("No applicable permissions
// were found for this user") for `.default`-style scopes.
func scopeRetryable(err error) bool {
	oe, ok := err.(*oauthError)
	if !ok {
		return false
	}
	if oe.Code == "invalid_scope" {
		return true
	}
	desc := strings.ToLower(oe.Description)
	return strings.Contains(desc, "aadsts90023") || strings.Contains(desc, "no applicable permissions")
}

// exchangeRefreshToken trades a refresh token for an access token using one
// scope string. It returns the access token, the (possibly rotated) refresh
// token and its lifetime.
func (f *Fetcher) exchangeRefreshToken(ctx context.Context, clientID, refreshToken, scope string) (string, string, time.Duration, error) {
	form := url.Values{}
	form.Set("client_id", collapseSpaces(clientID))
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", collapseSpaces(refreshToken))
	form.Set("scope", scope)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.graphTokenURL(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	res, err := f.graphHTTP().Do(req)
	if err != nil {
		return "", "", 0, fmt.Errorf("OAuth 令牌刷新失败: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", "", 0, fmt.Errorf("读取令牌响应失败: %w", err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var parsed struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		if json.Unmarshal(body, &parsed) == nil && parsed.Error != "" {
			return "", "", 0, &oauthError{Code: parsed.Error, Description: parsed.ErrorDescription}
		}
		return "", "", 0, fmt.Errorf("OAuth 令牌刷新失败 (%d)", res.StatusCode)
	}
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tok); err != nil {
		return "", "", 0, fmt.Errorf("解析令牌响应失败: %w", err)
	}
	if tok.AccessToken == "" {
		return "", "", 0, errors.New("OAuth 令牌刷新失败: 响应中没有 access_token")
	}
	next := tok.RefreshToken
	if next == "" {
		next = refreshToken
	}
	ttl := time.Duration(tok.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = 45 * time.Minute
	}
	return tok.AccessToken, next, ttl, nil
}

// oauthError is a structured error from the Microsoft identity endpoint.
type oauthError struct {
	Code        string
	Description string
}

func (e *oauthError) Error() string {
	if e.Description != "" {
		return fmt.Sprintf("OAuth 令牌刷新失败 (%s): %s", e.Code, e.Description)
	}
	return fmt.Sprintf("OAuth 令牌刷新失败 (%s)", e.Code)
}

// collapseSpaces removes every whitespace character from a credential. Copied
// refresh tokens occasionally contain line-wrap spaces that the token endpoint
// rejects with invalid_grant.
func collapseSpaces(s string) string { return strings.Join(strings.Fields(s), "") }

// tokenKey identifies an account for token caching. It deliberately ignores
// the refresh token: Microsoft rotates it on every exchange, so keying by it
// would miss the cache each time and trigger a refresh per request.
func tokenKey(cred Credentials) string {
	return "imap|" + collapseSpaces(cred.OAuthClientID) + "|" + strings.ToLower(strings.TrimSpace(cred.Email))
}

// accountLock returns the mutex for one account's token refresh.
func (f *Fetcher) accountLock(key string) *sync.Mutex {
	f.tokenMu.Lock()
	defer f.tokenMu.Unlock()
	if f.locks == nil {
		f.locks = map[string]*sync.Mutex{}
	}
	l, ok := f.locks[key]
	if !ok {
		l = &sync.Mutex{}
		f.locks[key] = l
	}
	return l
}

// imapAccessToken returns an access token for IMAP XOAUTH2, refreshing and
// caching it as needed. The scope list is tried in order: personal accounts
// accept outlook.office.com, work/school tenants only outlook.office365.com.
func (f *Fetcher) imapAccessToken(ctx context.Context, cred Credentials, force bool) (string, error) {
	if !cred.HasOAuth() {
		return "", errors.New("该账号未配置 Client ID + Refresh Token")
	}
	key := tokenKey(cred)

	// Fast path: a valid cached access token for this account.
	f.tokenMu.Lock()
	if !force && f.tokens != nil {
		if e, ok := f.tokens[key]; ok && time.Now().Before(e.expiry) {
			f.tokenMu.Unlock()
			return e.token, nil
		}
	}
	f.tokenMu.Unlock()

	// Serialize refreshes per account: exchanging the same refresh token twice
	// in parallel makes Microsoft invalidate the loser.
	lock := f.accountLock(key)
	lock.Lock()
	defer lock.Unlock()

	// Another goroutine may have refreshed while we waited for the lock.
	f.tokenMu.Lock()
	if f.tokens != nil {
		if e, ok := f.tokens[key]; ok && time.Now().Before(e.expiry) && !force {
			f.tokenMu.Unlock()
			return e.token, nil
		}
	}
	// Prefer the newest refresh token we know about (a previous rotation may
	// be newer than the credential snapshot the caller holds).
	refreshToken := collapseSpaces(cred.OAuthRefreshToken)
	if f.refresh != nil {
		if newer := f.refresh[key]; newer != "" {
			refreshToken = newer
		}
	}
	f.tokenMu.Unlock()

	var lastErr error
	for _, scope := range imapScopes {
		token, nextRefresh, ttl, err := f.exchangeRefreshToken(ctx, cred.OAuthClientID, refreshToken, scope)
		if err != nil {
			lastErr = err
			// Scope not valid for this app/account: try the next one.
			if scopeRetryable(err) {
				continue
			}
			return "", err
		}
		// Microsoft rotates the refresh token on every exchange; remember it
		// and persist it so the next refresh keeps working.
		f.tokenMu.Lock()
		if f.refresh == nil {
			f.refresh = map[string]string{}
		}
		f.refresh[key] = nextRefresh
		if f.tokens == nil {
			f.tokens = map[string]tokenCacheEntry{}
		}
		// Refresh slightly early so an in-flight request never uses a dead token.
		f.tokens[key] = tokenCacheEntry{token: token, expiry: time.Now().Add(ttl - time.Minute)}
		f.tokenMu.Unlock()
		if nextRefresh != refreshToken && f.cfg.OAuthOnRefresh != nil {
			f.cfg.OAuthOnRefresh(cred.Email, nextRefresh)
		}
		return token, nil
	}
	if lastErr == nil {
		lastErr = errors.New("OAuth 令牌刷新失败")
	}
	return "", lastErr
}

// graphHTTP builds a client honoring the configured timeout and proxy.
func (f *Fetcher) graphHTTP() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if f.dialer != nil {
		d := proxyDialer{d: f.dialer}
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return d.Dial(network, addr)
		}
	}
	return &http.Client{Timeout: f.cfg.Timeout, Transport: tr}
}

type graphRecipient struct {
	EmailAddress struct {
		Name    string `json:"name"`
		Address string `json:"address"`
	} `json:"emailAddress"`
}

type graphBody struct {
	ContentType string `json:"contentType"`
	Content     string `json:"content"`
}

type graphMessage struct {
	ID                string           `json:"id"`
	InternetMessageID string           `json:"internetMessageId"`
	Subject           string           `json:"subject"`
	From              *graphRecipient  `json:"from"`
	ToRecipients      []graphRecipient `json:"toRecipients"`
	ReceivedDateTime  string           `json:"receivedDateTime"`
	BodyPreview       string           `json:"bodyPreview"`
	IsRead            bool             `json:"isRead"`
	HasAttachments    bool             `json:"hasAttachments"`
	Body              *graphBody       `json:"body"`
}

type graphListResponse struct {
	Value    []graphMessage `json:"value"`
	NextLink string         `json:"@odata.nextLink"`
}

type graphAttachment struct {
	Name        string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int    `json:"size"`
}

type graphAttachmentResponse struct {
	Value []graphAttachment `json:"value"`
}

// graphError turns a Graph HTTP failure into a readable message.
func graphError(status int, body []byte) error {
	detail := ""
	var parsed struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		detail = parsed.Error.Message
		if parsed.Error.Code != "" {
			detail = parsed.Error.Code + ": " + detail
		}
	}
	switch status {
	case http.StatusUnauthorized:
		return errors.New("Graph 认证失败：访问令牌无效或已过期")
	case http.StatusForbidden:
		return errors.New("Graph 权限不足：需要 Mail.Read 权限")
	case http.StatusTooManyRequests:
		return errors.New("Graph 请求过于频繁，请稍后再试")
	}
	if detail != "" {
		return fmt.Errorf("Graph 请求失败 (%d): %s", status, detail)
	}
	return fmt.Errorf("Graph 请求失败 (%d)", status)
}

// graphDo issues one authenticated GET request with the static Graph token and
// decodes the JSON response.
func (f *Fetcher) graphDo(ctx context.Context, cred Credentials, path string, q url.Values, out any) error {
	u := f.graphBase() + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}

	attempt := func(token string) (int, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return 0, nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")

		res, err := f.graphHTTP().Do(req)
		if err != nil {
			return 0, nil, fmt.Errorf("Graph 请求失败: %w", err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		if err != nil {
			return 0, nil, fmt.Errorf("读取 Graph 响应失败: %w", err)
		}
		return res.StatusCode, body, nil
	}

	token := strings.TrimSpace(cred.GraphToken)
	if token == "" {
		return errors.New("该账号未配置 Graph 访问令牌")
	}
	status, body, err := attempt(token)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return graphError(status, body)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return fmt.Errorf("解析 Graph 响应失败: %w", err)
		}
	}
	return nil
}

// graphUID derives a stable numeric UID from a Graph message id so list keys
// stay unique while RemoteID carries the real identifier.
func graphUID(id string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(id))
	if v := h.Sum32(); v != 0 {
		return v
	}
	return 1
}

func graphToSummary(m graphMessage, folder graphFolder) Summary {
	s := Summary{
		UID:         graphUID(m.ID),
		Mailbox:     folder.id,
		Subject:     m.Subject,
		Date:        parseGraphTime(m.ReceivedDateTime),
		Seen:        m.IsRead,
		Snippet:     truncateRunes(collapseWhitespace(stripMIMENoise(m.BodyPreview)), 200),
		MessageID:   m.InternetMessageID,
		RemoteID:    m.ID,
		HasAttachmt: m.HasAttachments,
		FolderLabel: folder.label,
	}
	if m.From != nil {
		s.From = m.From.EmailAddress.Address
		s.FromName = m.From.EmailAddress.Name
	}
	if len(m.ToRecipients) > 0 {
		tos := make([]string, 0, len(m.ToRecipients))
		for _, r := range m.ToRecipients {
			if r.EmailAddress.Address != "" {
				tos = append(tos, r.EmailAddress.Address)
			}
		}
		s.To = strings.Join(tos, ", ")
	}
	s.Codes = FindCodes(s.Subject, s.Snippet)
	return s
}

func parseGraphTime(v string) int64 {
	if v == "" {
		return 0
	}
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.Unix()
	}
	if t, err := time.Parse("2006-01-02T15:04:05.9999999Z", v); err == nil {
		return t.Unix()
	}
	return 0
}

// graphLatest lists the newest messages of the requested folders over Graph.
func (f *Fetcher) graphLatest(ctx context.Context, cred Credentials, limit int, folder string) (FetchResult, error) {
	start := time.Now()
	res := FetchResult{Email: cred.Email, Provider: string(cred.Provider), Transport: "graph"}
	if res.Provider == "" {
		res.Provider = "outlook"
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}

	var all []Summary
	for _, fld := range graphFolders(folder) {
		if err := ctx.Err(); err != nil {
			break
		}
		q := url.Values{}
		q.Set("$top", fmt.Sprintf("%d", limit))
		q.Set("$orderby", "receivedDateTime desc")
		q.Set("$select", "id,internetMessageId,subject,from,toRecipients,receivedDateTime,bodyPreview,isRead,hasAttachments")
		var page graphListResponse
		if err := f.graphDo(ctx, cred, "/me/mailFolders/"+fld.id+"/messages", q, &page); err != nil {
			if len(all) == 0 && res.Error == "" {
				res.Error = err.Error()
			}
			continue
		}
		for _, m := range page.Value {
			all = append(all, graphToSummary(m, fld))
		}
	}
	sortByDateDesc(all)
	if len(all) > limit {
		all = all[:limit]
	}
	res.Messages = all
	if len(all) > 0 {
		res.Error = ""
	}
	res.OK = res.Error == ""
	res.FetchedAt = time.Now().Unix()
	res.DurationMS = time.Since(start).Milliseconds()
	return res, nil
}

func sortByDateDesc(msgs []Summary) {
	// simple insertion sort keeps the slice in place without extra allocations
	for i := 1; i < len(msgs); i++ {
		for j := i; j > 0 && msgs[j-1].Date < msgs[j].Date; j-- {
			msgs[j-1], msgs[j] = msgs[j], msgs[j-1]
		}
	}
}

// graphVerify checks the token and mailbox access with a lightweight /me call.
func (f *Fetcher) graphVerify(ctx context.Context, cred Credentials) error {
	q := url.Values{}
	q.Set("$select", "id,mail,userPrincipalName")
	return f.graphDo(ctx, cred, "/me", q, nil)
}

// MessageByRemoteID fetches a Graph message and its attachment list.
func (f *Fetcher) MessageByRemoteID(ctx context.Context, cred Credentials, mailbox, remoteID string) (Detail, error) {
	if strings.TrimSpace(remoteID) == "" {
		return Detail{}, errors.New("缺少邮件 ID")
	}
	if !cred.HasGraph() {
		return Detail{}, errors.New("该账号未配置 Graph 访问令牌")
	}
	fld := graphFolder{id: mailbox, label: mailboxLabel(mailbox)}
	if fld.id == "" {
		fld.id = "inbox"
	}
	q := url.Values{}
	q.Set("$select", "id,internetMessageId,subject,from,toRecipients,receivedDateTime,body,isRead,hasAttachments")
	var m graphMessage
	if err := f.graphDo(ctx, cred, "/me/messages/"+url.PathEscape(remoteID), q, &m); err != nil {
		return Detail{}, err
	}

	detail := Detail{Summary: graphToSummary(m, fld)}
	if m.Body != nil {
		if strings.EqualFold(m.Body.ContentType, "html") {
			detail.HTML = sanitizer.Sanitize(m.Body.Content)
			detail.Text = htmlToText(detail.HTML)
		} else {
			detail.Text = m.Body.Content
		}
	}
	if m.HasAttachments {
		aq := url.Values{}
		aq.Set("$select", "name,contentType,size")
		var atts graphAttachmentResponse
		if err := f.graphDo(ctx, cred, "/me/messages/"+url.PathEscape(remoteID)+"/attachments", aq, &atts); err == nil {
			for _, a := range atts.Value {
				name := a.Name
				if name == "" {
					name = "attachment"
				}
				detail.Attachments = append(detail.Attachments, Attachment{
					Filename: name,
					MimeType: a.ContentType,
					Size:     a.Size,
				})
			}
		}
	}
	if detail.Text == "" && detail.HTML != "" {
		detail.Text = htmlToText(detail.HTML)
	}
	detail.Codes = FindCodes(detail.Subject, detail.Text, detail.HTML)
	return detail, nil
}
