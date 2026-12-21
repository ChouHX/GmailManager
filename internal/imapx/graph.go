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

// graphDo issues one authenticated GET request and decodes the JSON response.
func (f *Fetcher) graphDo(ctx context.Context, cred Credentials, path string, q url.Values, out any) error {
	u := f.graphBase() + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cred.GraphToken))
	req.Header.Set("Accept", "application/json")

	res, err := f.graphHTTP().Do(req)
	if err != nil {
		return fmt.Errorf("Graph 请求失败: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("读取 Graph 响应失败: %w", err)
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return graphError(res.StatusCode, body)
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
	if strings.TrimSpace(cred.GraphToken) == "" {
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
