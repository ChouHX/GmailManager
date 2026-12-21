// Package imapx fetches messages from Gmail / Outlook / GMX / mail.com /
// WEB.DE over IMAP. Gmail requires an app password, GMX / mail.com / web.de
// use the account password, and Outlook can use either IMAP or the Microsoft
// Graph transport (Credentials.GraphToken).
package imapx

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-message"
	"github.com/emersion/go-message/charset"
	"github.com/emersion/go-message/mail"
	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/proxy"

	"gmailmanager/internal/provider"
)

// Folder keys understood by the API.
const (
	FolderAuto  = "auto"  // INBOX + spam + trash, merged by date
	FolderInbox = "inbox" // INBOX only
	FolderSpam  = "spam"
	FolderTrash = "trash"
)

func init() {
	// Teach go-message how to decode non UTF-8 charsets.
	message.CharsetReader = charset.Reader
	imap.CharsetReader = charset.Reader
}

// Credentials describes a mailbox login.
type Credentials struct {
	Email string
	// Secret is the password handed to IMAP: Gmail app password, or the
	// account password for GMX / mail.com / WEB.DE.
	Secret string
	// Provider selects IMAP hosts and folder names. Empty means Gmail.
	Provider provider.Key
	// GraphToken switches Outlook accounts to the Microsoft Graph transport
	// (a static access token).
	GraphToken string
	// OAuthClientID + OAuthRefreshToken authenticate Outlook IMAP with XOAUTH2:
	// the refresh token is exchanged for a short lived access token on demand.
	OAuthClientID     string
	OAuthRefreshToken string
	// Host / Port override the provider defaults when set.
	Host string
	Port int
}

// AppPassword keeps the old field name working for Gmail callers.
func (c Credentials) AppPassword() string { return c.Secret }

// Config controls connection and fetch behaviour.
type Config struct {
	// Host is used for accounts without an explicit host (mostly tests).
	Host    string
	Port    int
	Timeout time.Duration
	// Plaintext disables TLS. Only for tests.
	Plaintext bool
	// ProxyURL routes IMAP connections through a SOCKS5 / HTTP proxy, e.g.
	// socks5://127.0.0.1:10808. Empty connects directly.
	ProxyURL string
	// GraphBaseURL overrides the Microsoft Graph endpoint (tests).
	GraphBaseURL string
	// GraphTokenURL overrides the OAuth token endpoint (tests).
	GraphTokenURL string
	// GraphTenant is the Microsoft identity tenant: "common" works for both
	// personal (outlook.com) and work/school accounts.
	GraphTenant string
	// OAuthOnRefresh is called when Microsoft rotates the refresh token, so the
	// caller can persist the new one.
	OAuthOnRefresh func(email, refreshToken string)
}

// HasGraph reports whether credentials should be fetched over Graph.
func (c Credentials) HasGraph() bool {
	return strings.TrimSpace(c.GraphToken) != ""
}

// HasOAuth reports whether the mailbox authenticates over IMAP with XOAUTH2
// using an OAuth client id + refresh token (the usual Outlook pool layout).
func (c Credentials) HasOAuth() bool {
	return strings.TrimSpace(c.OAuthClientID) != "" && strings.TrimSpace(c.OAuthRefreshToken) != ""
}

// Fetcher connects to IMAP servers (and Microsoft Graph for Outlook).
type Fetcher struct {
	cfg Config
	// proxy dialer built once from cfg.ProxyURL (nil = direct).
	dialer proxy.Dialer
	// tokenMu guards tokens (the cache of OAuth access tokens), refresh (the
	// latest known refresh token per account) and locks (per-account refresh
	// mutexes) so concurrent fetches never exchange the same refresh token
	// twice — Microsoft rotates it on every exchange and invalidates the old
	// one (AADSTS70000 invalid_grant).
	tokenMu sync.Mutex
	tokens  map[string]tokenCacheEntry
	refresh map[string]string
	locks   map[string]*sync.Mutex
}

// New creates a Fetcher.
func New(cfg Config) *Fetcher {
	if cfg.Host == "" {
		cfg.Host = "imap.gmail.com"
	}
	if cfg.Port == 0 {
		cfg.Port = provider.DefaultPort
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	f := &Fetcher{cfg: cfg}
	if strings.TrimSpace(cfg.ProxyURL) != "" {
		u, err := url.Parse(strings.TrimSpace(cfg.ProxyURL))
		if err != nil {
			log.Printf("imap: invalid proxy url %q: %v", cfg.ProxyURL, err)
		} else if d, err := proxy.FromURL(u, proxy.Direct); err != nil {
			log.Printf("imap: cannot use proxy %q: %v", cfg.ProxyURL, err)
		} else {
			f.dialer = d
		}
	}
	return f
}

// ProxyEnabled reports whether IMAP traffic goes through a proxy.
func (f *Fetcher) ProxyEnabled() bool { return f.dialer != nil }

// Summary is the lightweight message header shown in list views.
type Summary struct {
	UID       uint32   `json:"uid"`
	Mailbox   string   `json:"mailbox"`
	Subject   string   `json:"subject"`
	From      string   `json:"from"`
	FromName  string   `json:"fromName"`
	To        string   `json:"to"`
	Date      int64    `json:"date"`
	Size      uint32   `json:"size"`
	Seen      bool     `json:"seen"`
	Flags     []string `json:"flags"`
	Snippet   string   `json:"snippet,omitempty"`
	MessageID string   `json:"messageId,omitempty"`
	// RemoteID is the provider-native message id (Microsoft Graph). When set
	// the detail endpoint uses it instead of the numeric UID.
	RemoteID    string `json:"remoteId,omitempty"`
	HasAttachmt bool   `json:"hasAttachment"`
	FolderLabel string `json:"folderLabel"`
	// Codes are 6-digit verification codes found in subject / snippet / body.
	Codes []string `json:"codes,omitempty"`
}

// Attachment describes one non-inline part.
type Attachment struct {
	Filename string `json:"filename"`
	MimeType string `json:"mimeType"`
	Size     int    `json:"size"`
	PartPath string `json:"partPath"`
}

// Detail is the full message body plus attachments.
type Detail struct {
	Summary
	Text        string       `json:"text"`
	HTML        string       `json:"html"`
	RawHTML     bool         `json:"rawHtml"`
	Attachments []Attachment `json:"attachments"`
	Codes       []string     `json:"codes,omitempty"`
}

// FetchResult is the outcome of one account fetch.
type FetchResult struct {
	Email      string    `json:"email"`
	AccountID  int64     `json:"accountId"`
	OK         bool      `json:"ok"`
	Error      string    `json:"error,omitempty"`
	Messages   []Summary `json:"messages"`
	FetchedAt  int64     `json:"fetchedAt"`
	DurationMS int64     `json:"durationMs"`
	Provider   string    `json:"provider,omitempty"`
	Host       string    `json:"host,omitempty"`
	// Transport is "imap" or "graph".
	Transport string `json:"transport,omitempty"`
}

var sanitizer = newSanitizer()

func newSanitizer() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("a", "b", "blockquote", "br", "caption", "code", "col", "colgroup", "dd", "div",
		"dl", "dt", "em", "figcaption", "figure", "h1", "h2", "h3", "h4", "h5", "h6", "hr", "i", "img",
		"li", "ol", "p", "pre", "s", "small", "span", "strong", "sub", "sup", "table", "tbody", "td",
		"tfoot", "th", "thead", "tr", "u", "ul")
	p.AllowAttrs("href", "title").OnElements("a")
	p.AllowAttrs("src", "alt", "title", "width", "height").OnElements("img")
	p.AllowAttrs("align", "colspan", "rowspan", "width", "height", "border", "cellpadding", "cellspacing", "bgcolor", "valign").OnElements("table", "td", "th", "tr", "tbody", "thead", "tfoot")
	p.AllowAttrs("class", "style", "dir", "align").Globally()
	p.AllowStyles("color", "background-color", "font-weight", "font-style", "font-size", "font-family",
		"text-align", "text-decoration", "margin", "margin-left", "margin-right", "margin-top",
		"margin-bottom", "padding", "padding-left", "padding-right", "padding-top", "padding-bottom",
		"border", "border-collapse", "border-spacing", "width", "height", "max-width", "line-height",
		"vertical-align", "display", "white-space", "word-break", "overflow-wrap").Globally()
	p.AllowURLSchemes("http", "https", "mailto", "data")
	p.AllowDataAttributes()
	p.AddTargetBlankToFullyQualifiedLinks(true)
	p.RequireNoReferrerOnFullyQualifiedLinks(true)
	return p
}

// proxyDialer adapts proxy.Dialer to the go-imap Dialer interface (which only
// has Dial) while still honouring the context through a deadline.
type proxyDialer struct {
	d      proxy.Dialer
	ctx    context.Context
	direct net.Dialer
}

func (p proxyDialer) Dial(network, addr string) (net.Conn, error) {
	if cd, ok := p.d.(proxy.ContextDialer); ok {
		return cd.DialContext(p.ctx, network, addr)
	}
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := p.d.Dial(network, addr)
		ch <- result{c, err}
	}()
	select {
	case r := <-ch:
		return r.conn, r.err
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	}
}

// endpoints resolves the IMAP servers to try for a credential set.
func (f *Fetcher) endpoints(cred Credentials) []provider.Endpoint {
	if strings.TrimSpace(cred.Host) != "" {
		port := cred.Port
		if port <= 0 {
			port = provider.DefaultPort
		}
		return []provider.Endpoint{{Host: strings.TrimSpace(cred.Host), Port: port}}
	}
	// An explicitly configured server (anything other than the Gmail default)
	// overrides every provider. This keeps GM_IMAP_HOST usable for relays and
	// for the in-process test server.
	if f.cfg.Host != "" && f.cfg.Host != defaultGmailHost {
		port := f.cfg.Port
		if cred.Port > 0 {
			port = cred.Port
		}
		return []provider.Endpoint{{Host: f.cfg.Host, Port: port}}
	}
	eps := provider.Endpoints(provider.Key(cred.Provider), cred.Email)
	if len(eps) == 0 {
		eps = []provider.Endpoint{{Host: f.cfg.Host, Port: f.cfg.Port}}
	}
	if cred.Port > 0 {
		for i := range eps {
			eps[i].Port = cred.Port
		}
	}
	return eps
}

// defaultGmailHost is the host a config value must differ from to be treated
// as an override.
const defaultGmailHost = "imap.gmail.com"

// dial opens one IMAP connection, trying each endpoint until one answers.
func (f *Fetcher) dial(ctx context.Context, cred Credentials) (*client.Client, string, error) {
	eps := f.endpoints(cred)
	var lastErr error
	for _, ep := range eps {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		c, err := f.dialEndpoint(ctx, ep)
		if err != nil {
			lastErr = err
			continue
		}
		return c, ep.Host, nil
	}
	if lastErr == nil {
		lastErr = errors.New("没有可用的 IMAP 服务器")
	}
	return nil, "", lastErr
}

func (f *Fetcher) dialEndpoint(ctx context.Context, ep provider.Endpoint) (*client.Client, error) {
	addr := net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port))
	var (
		c   *client.Client
		err error
	)
	if f.dialer != nil {
		d := proxyDialer{d: f.dialer, ctx: ctx}
		if f.cfg.Plaintext {
			c, err = client.DialWithDialer(d, addr)
		} else {
			c, err = client.DialWithDialerTLS(d, addr, &tls.Config{ServerName: ep.Host, MinVersion: tls.VersionTLS12})
		}
		if err != nil {
			return nil, fmt.Errorf("经代理连接 %s 失败: %w", addr, err)
		}
	} else {
		dialer := &net.Dialer{Timeout: 15 * time.Second}
		if f.cfg.Plaintext {
			c, err = client.DialWithDialer(dialer, addr)
		} else {
			c, err = client.DialWithDialerTLS(dialer, addr, &tls.Config{ServerName: ep.Host, MinVersion: tls.VersionTLS12})
		}
		if err != nil {
			return nil, fmt.Errorf("connect %s: %w", addr, err)
		}
	}
	c.Timeout = f.cfg.Timeout
	c.ErrorLog = log.New(io.Discard, "", 0)
	// Make sure a cancelled context tears the connection down.
	go func() {
		select {
		case <-ctx.Done():
			c.Terminate()
		case <-c.LoggedOut():
		}
	}()
	return c, nil
}

// session is an authenticated IMAP connection plus the mailbox view for the
// provider it belongs to.
type session struct {
	c       *client.Client
	cred    Credentials
	host    string
	boxes   []imap.MailboxInfo
	boxesOK bool
	cancel  context.CancelFunc
}

func (s *session) listOnce() []imap.MailboxInfo {
	if s.boxesOK {
		return s.boxes
	}
	s.boxes = listMailboxes(s.c)
	s.boxesOK = true
	return s.boxes
}

func (s *session) close() {
	if s.c != nil {
		_ = s.c.Logout()
		s.c.Terminate()
		s.c = nil
	}
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

// open connects, authenticates and returns a session. The context stays alive
// until the session is closed. Transient network failures (Outlook closes or
// stalls connections while throttling) are retried a couple of times.
func (f *Fetcher) open(ctx context.Context, cred Credentials, timeout time.Duration) (*session, error) {
	const attempts = 4
	var lastErr error
	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		s, err := f.openOnce(ctx, cred, timeout)
		if err == nil {
			return s, nil
		}
		lastErr = err
		if !transientConnErr(err) {
			return nil, err
		}
	}
	return nil, lastErr
}

// transientConnErr reports whether an IMAP error is worth retrying: dropped or
// stalled connections, not bad credentials.
func transientConnErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, s := range []string{
		"connection closed", "connection reset", "broken pipe", "unexpected eof",
		"i/o timeout", "timeout", "eof", "connection refused by server", "server closed",
		// Outlook returns this while throttling or when the mailbox session is
		// temporarily unavailable; a retry usually succeeds.
		"authenticated but not connected", "mailbox is not available", "temporarily unavailable",
		"try again later", "too many connections",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// openOnce performs a single connect + authenticate attempt.
func (f *Fetcher) openOnce(ctx context.Context, cred Credentials, timeout time.Duration) (*session, error) {
	sctx, cancel := context.WithTimeout(ctx, timeout)
	c, host, err := f.dial(sctx, cred)
	if err != nil {
		cancel()
		return nil, err
	}
	if cred.HasOAuth() {
		token, err := f.imapAccessToken(sctx, cred, false)
		if err != nil {
			c.Logout()
			c.Terminate()
			cancel()
			return nil, err
		}
		if err := c.Authenticate(newXOAuth2Client(cred.Email, token)); err != nil {
			c.Logout()
			c.Terminate()
			cancel()
			// Transient server answers (throttling, "not connected") are retried
			// by open(); only translate the permanent ones here.
			if transientConnErr(err) {
				return nil, err
			}
			return nil, friendlyXOAuthErr(err)
		}
	} else if err := c.Login(cred.Email, cred.Secret); err != nil {
		c.Logout()
		c.Terminate()
		cancel()
		if transientConnErr(err) {
			return nil, err
		}
		return nil, friendlyLoginErr(err)
	}
	return &session{c: c, cred: cred, host: host, cancel: cancel}, nil
}

// friendlyXOAuthErr turns an XOAUTH2 failure into a readable message.
func friendlyXOAuthErr(err error) error {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "authenticated but not connected"), strings.Contains(msg, "not available"):
		return errors.New("Outlook 暂时无法连接该邮箱（服务端限流或临时故障，请稍后重试）")
	case strings.Contains(msg, "invalid credentials"), strings.Contains(msg, "authenticate failed"),
		strings.Contains(msg, "authentication failed"), strings.Contains(msg, "invalid"):
		return errors.New("OAuth 登录失败：访问令牌无效或缺少 IMAP.AccessAsUser.All 权限")
	case strings.Contains(msg, "too many"):
		return errors.New("OAuth 登录失败：尝试次数过多，请稍后再试")
	default:
		return fmt.Errorf("OAuth 登录失败：%w", err)
	}
}

// Verify logs in and selects INBOX, closing the connection afterwards.
func (f *Fetcher) Verify(ctx context.Context, cred Credentials) error {
	if cred.HasGraph() {
		return f.graphVerify(ctx, cred)
	}
	s, err := f.open(ctx, cred, f.cfg.Timeout)
	if err != nil {
		return err
	}
	defer s.close()
	if _, err := s.c.Select(imap.InboxName, true); err != nil {
		return fmt.Errorf("select INBOX: %w", err)
	}
	return nil
}

func friendlyLoginErr(err error) error {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "invalid credentials"),
		strings.Contains(msg, "authentication failed"),
		strings.Contains(msg, "username and password not accepted"),
		strings.Contains(msg, "invalid username or password"),
		strings.Contains(msg, "invalid login"),
		strings.Contains(msg, "login failed"):
		return errors.New("登录失败：账号或密码不正确（Gmail 需使用 16 位应用专用密码）")
	case strings.Contains(msg, "application-specific password required"):
		return errors.New("登录失败：需要应用专用密码，请勿使用账号主密码")
	case strings.Contains(msg, "too many"):
		return errors.New("登录失败：尝试次数过多，请稍后再试")
	case strings.Contains(msg, "lookup failed"):
		return errors.New("登录失败：账号不存在或已被停用（Lookup failed）")
	default:
		return fmt.Errorf("登录失败：%w", err)
	}
}

// mailboxLabel maps a raw IMAP mailbox name to its UI label.
func mailboxLabel(name string) string {
	lower := strings.ToLower(name)
	switch {
	case lower == "inbox":
		return "收件箱"
	case strings.Contains(lower, "spam"), strings.Contains(lower, "junk"), strings.Contains(lower, "spamverdacht"), strings.Contains(lower, "unerwünscht"):
		return "垃圾邮件"
	case strings.Contains(lower, "trash"), strings.Contains(lower, "deleted"), strings.Contains(lower, "gelöscht"), strings.Contains(lower, "papierkorb"):
		return "已删除"
	case strings.Contains(lower, "sent"):
		return "已发送"
	case strings.Contains(lower, "draft"):
		return "草稿"
	default:
		return name
	}
}

// mailboxTarget is a mailbox we want to read.
type mailboxTarget struct {
	name  string
	label string
}

func (f *Fetcher) resolveMailboxes(s *session, folder string) []mailboxTarget {
	switch strings.ToLower(folder) {
	case FolderInbox:
		return []mailboxTarget{{imap.InboxName, "收件箱"}}
	case FolderSpam:
		return []mailboxTarget{{findBox(s, "spam"), "垃圾邮件"}}
	case FolderTrash:
		return []mailboxTarget{{findBox(s, "trash"), "已删除"}}
	default:
		return []mailboxTarget{
			{imap.InboxName, "收件箱"},
			{findBox(s, "spam"), "垃圾邮件"},
			{findBox(s, "trash"), "已删除"},
		}
	}
}

func listMailboxes(c *client.Client) []imap.MailboxInfo {
	ch := make(chan *imap.MailboxInfo, 64)
	go func() {
		_ = c.List("", "*", ch)
	}()
	var out []imap.MailboxInfo
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, *m)
		case <-deadline:
			return out
		}
	}
}

func hasAttr(m imap.MailboxInfo, attr string) bool {
	for _, a := range m.Attributes {
		if strings.EqualFold(a, attr) {
			return true
		}
	}
	return false
}

// findBox locates the spam or trash mailbox: special-use flag first, then the
// provider's known names, then a fuzzy match on the mailbox name.
func findBox(s *session, kind string) string {
	boxes := s.listOnce()
	var want string
	if kind == "spam" {
		want = imap.JunkAttr
	} else {
		want = imap.TrashAttr
	}
	for _, m := range boxes {
		if hasAttr(m, want) {
			return m.Name
		}
	}
	spamNames, trashNames := provider.MailboxCandidates(provider.Key(s.cred.Provider))
	names := trashNames
	if kind == "spam" {
		names = spamNames
	}
	for _, name := range names {
		for _, m := range boxes {
			if strings.EqualFold(m.Name, name) {
				return m.Name
			}
		}
	}
	// Fuzzy fallback: a mailbox whose label matches the wanted kind.
	for _, m := range boxes {
		if mailboxLabel(m.Name) != "收件箱" && mailboxLabel(m.Name) == mailboxLabel(names[0]) {
			return m.Name
		}
	}
	if kind == "spam" {
		return "Spam"
	}
	return "Trash"
}

// Latest returns up to limit newest messages across the requested folder.
func (f *Fetcher) Latest(ctx context.Context, cred Credentials, limit int, folder string) (FetchResult, error) {
	if cred.HasGraph() {
		return f.graphLatest(ctx, cred, limit, folder)
	}
	start := time.Now()
	res := FetchResult{Email: cred.Email, Provider: string(cred.Provider), Transport: "imap"}
	if res.Provider == "" {
		res.Provider = string(provider.Gmail)
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}

	s, err := f.open(ctx, cred, f.cfg.Timeout)
	if err != nil {
		res.Error = err.Error()
		res.FetchedAt = time.Now().Unix()
		res.DurationMS = time.Since(start).Milliseconds()
		return res, err
	}
	defer s.close()
	res.Host = s.host

	all := []Summary{}
	for _, box := range f.resolveMailboxes(s, folder) {
		msgs, err := f.fetchMailbox(s.c, box, limit)
		if err != nil {
			if len(all) == 0 && res.Error == "" {
				res.Error = fmt.Sprintf("%s: %v", box.label, err)
			}
			continue
		}
		all = append(all, msgs...)
	}

	sort.SliceStable(all, func(i, j int) bool { return all[i].Date > all[j].Date })
	if len(all) > limit {
		all = all[:limit]
	}
	res.Messages = all
	// A missing spam/trash folder is normal on some accounts: only report an
	// error when nothing at all could be read.
	if len(all) > 0 {
		res.Error = ""
	}
	res.OK = res.Error == ""
	res.FetchedAt = time.Now().Unix()
	res.DurationMS = time.Since(start).Milliseconds()
	return res, nil
}

func (f *Fetcher) fetchMailbox(c *client.Client, box mailboxTarget, limit int) ([]Summary, error) {
	status, err := c.Select(box.name, true)
	if err != nil {
		return nil, err
	}
	if status.Messages == 0 {
		return nil, nil
	}
	from := uint32(1)
	if status.Messages > uint32(limit) {
		from = status.Messages - uint32(limit) + 1
	}
	seqset := new(imap.SeqSet)
	seqset.AddRange(from, status.Messages)

	items := []imap.FetchItem{
		imap.FetchUid,
		imap.FetchFlags,
		imap.FetchInternalDate,
		imap.FetchRFC822Size,
		imap.FetchEnvelope,
		imap.FetchBodyStructure,
	}
	section := &imap.BodySectionName{BodyPartName: imap.BodyPartName{Specifier: imap.TextSpecifier}, Peek: true, Partial: []int{0, 4096}}
	items = append(items, section.FetchItem())

	ch := make(chan *imap.Message, 32)
	done := make(chan error, 1)
	go func() { done <- c.Fetch(seqset, items, ch) }()

	var out []Summary
	for msg := range ch {
		out = append(out, toSummary(msg, box, section))
	}
	if err := <-done; err != nil {
		return out, err
	}
	return out, nil
}

func toSummary(msg *imap.Message, box mailboxTarget, section *imap.BodySectionName) Summary {
	s := Summary{UID: msg.Uid, Mailbox: box.name, FolderLabel: box.label, Size: msg.Size}
	if !msg.InternalDate.IsZero() {
		s.Date = msg.InternalDate.Unix()
	}
	if msg.Envelope != nil {
		s.Subject = msg.Envelope.Subject
		s.MessageID = msg.Envelope.MessageId
		if !msg.Envelope.Date.IsZero() && s.Date == 0 {
			s.Date = msg.Envelope.Date.Unix()
		}
		if len(msg.Envelope.From) > 0 {
			from := msg.Envelope.From[0]
			s.From = from.Address()
			s.FromName = from.PersonalName
		}
		if len(msg.Envelope.To) > 0 {
			var tos []string
			for _, a := range msg.Envelope.To {
				tos = append(tos, a.Address())
			}
			s.To = strings.Join(tos, ", ")
		}
	}
	for _, fl := range msg.Flags {
		if strings.EqualFold(fl, imap.SeenFlag) {
			s.Seen = true
		}
	}
	s.Flags = msg.Flags
	if bs := msg.BodyStructure; bs != nil {
		s.HasAttachmt = bodyHasAttachment(bs)
	}
	if lit := msg.GetBody(section); lit != nil {
		if b, err := io.ReadAll(io.LimitReader(lit, 16<<10)); err == nil {
			s.Snippet = makeSnippet(string(b))
			// Codes are searched in subject + cleaned preview text: the raw
			// fragment contains MIME boundaries whose hex can look like codes.
			preview := collapseWhitespace(htmlToText(stripMIMENoise(string(b))))
			s.Codes = findCodes(s.Subject, preview)
		}
	}
	if len(s.Codes) == 0 {
		s.Codes = findCodes(s.Subject, s.Snippet)
	}
	return s
}

func bodyHasAttachment(bs *imap.BodyStructure) bool {
	if bs == nil {
		return false
	}
	if strings.EqualFold(bs.Disposition, "attachment") {
		return true
	}
	if strings.HasPrefix(strings.ToLower(bs.MIMEType+"/"+bs.MIMESubType), "image/") && strings.EqualFold(bs.Disposition, "inline") {
		return false
	}
	for _, p := range bs.Parts {
		if bodyHasAttachment(p) {
			return true
		}
	}
	return false
}

// makeSnippet builds the one-line preview shown in list views.
func makeSnippet(raw string) string {
	return truncateRunes(collapseWhitespace(htmlToText(stripMIMENoise(raw))), 200)
}

// collapseWhitespace joins all whitespace runs into single spaces.
func collapseWhitespace(s string) string { return strings.Join(strings.Fields(s), " ") }

// truncateRunes cuts a string to at most n runes.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// mimeNoiseRe matches lines that belong to the MIME framing rather than to the
// message text: boundaries, part headers and encoding hints. The partial body
// fetch used for snippets returns the raw wire format, so those lines would
// otherwise dominate the preview.
var mimeNoiseRe = regexp.MustCompile(`(?im)^\s*(-{2,}\S*|boundary\s*=.*|content-type\s*:.*|content-transfer-encoding\s*:.*|content-disposition\s*:.*|mime-version\s*:.*|charset\s*=.*|=+_[A-Za-z0-9_=-]+.*)$`)

// mimeNoiseInlineRe removes header and boundary fragments that share a line
// with real text, which happens when the partial body fetch starts in the
// middle of a header block.
var mimeNoiseInlineRe = regexp.MustCompile(`(?i)(-{2,}[=_A-Za-z0-9.-]{6,}|[=_-]{2,}Part_[A-Za-z0-9_=-]+|content-type\s*:[^\r\n]*(;[^\r\n]*)?|content-transfer-encoding\s*:[^\r\n]*|boundary\s*=\s*"[^"]*"|boundary\s*=\s*[^\s;]+|charset\s*=\s*"?[\w.-]+"?)`)

func stripMIMENoise(raw string) string {
	lower := strings.ToLower(raw)
	if !strings.Contains(lower, "content-type") && !strings.Contains(lower, "boundary") &&
		!strings.Contains(raw, "--=") && !strings.Contains(lower, "content-transfer-encoding") {
		return raw
	}
	// Mail bodies use CRLF. Normalise first: the line-anchored patterns below
	// only work with plain LF line endings.
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	// The partial fetch usually starts mid-header. Keep the part after the
	// header block (the first blank line), then drop the remaining framing
	// lines, and finally any framing fragments left inside text lines.
	if idx := strings.Index(raw, "\n\n"); idx >= 0 {
		head := raw[:idx]
		if strings.Contains(strings.ToLower(head), "content-") || strings.Contains(head, "charset") {
			raw = raw[idx+2:]
		}
	}
	trimmed := mimeNoiseRe.ReplaceAllString(raw, "")
	if strings.TrimSpace(trimmed) != "" {
		raw = trimmed
	}
	raw = mimeNoiseInlineRe.ReplaceAllString(raw, " ")
	return raw
}

func htmlToText(raw string) string {
	repl := strings.NewReplacer("<br>", "\n", "<br/>", "\n", "<br />", "\n", "</p>", "\n", "</div>", "\n", "</tr>", "\n", "</td>", " ")
	s := repl.Replace(raw)
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
			b.WriteRune(' ')
		case !inTag:
			b.WriteRune(r)
		}
	}
	out := b.String()
	out = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&quot;", "\"", "&#39;", "'").Replace(out)
	return out
}

// MessageRef fetches one message for either transport: Graph accounts use the
// remote message id, IMAP accounts the numeric UID.
func (f *Fetcher) MessageRef(ctx context.Context, cred Credentials, mailbox string, uid uint32, remoteID string) (Detail, error) {
	if cred.HasGraph() {
		if remoteID == "" {
			return Detail{}, errors.New("Graph 取件缺少邮件 ID")
		}
		return f.MessageByRemoteID(ctx, cred, mailbox, remoteID)
	}
	return f.Message(ctx, cred, mailbox, uid)
}

// Message fetches the full content of one message over IMAP.
func (f *Fetcher) Message(ctx context.Context, cred Credentials, mailbox string, uid uint32) (Detail, error) {
	if cred.HasGraph() {
		return Detail{}, errors.New("Graph 取件需要使用邮件 ID 而非 UID")
	}
	s, err := f.open(ctx, cred, f.cfg.Timeout)
	if err != nil {
		return Detail{}, err
	}
	defer s.close()
	if mailbox == "" {
		mailbox = imap.InboxName
	}
	if _, err := s.c.Select(mailbox, true); err != nil {
		return Detail{}, fmt.Errorf("select %s: %w", mailbox, err)
	}

	seqset := new(imap.SeqSet)
	seqset.AddNum(uid)
	section := &imap.BodySectionName{Peek: true}
	items := []imap.FetchItem{imap.FetchUid, imap.FetchEnvelope, imap.FetchFlags, imap.FetchInternalDate, imap.FetchRFC822Size, section.FetchItem()}

	ch := make(chan *imap.Message, 4)
	done := make(chan error, 1)
	go func() { done <- s.c.UidFetch(seqset, items, ch) }()

	var msg *imap.Message
	for m := range ch {
		msg = m
	}
	if err := <-done; err != nil {
		return Detail{}, err
	}
	if msg == nil {
		return Detail{}, errors.New("邮件不存在或已被删除")
	}

	// Read the body first: GetBody returns a one-shot reader, and toSummary
	// would otherwise consume it before we can parse the message.
	var raw []byte
	if lit := msg.GetBody(section); lit != nil {
		raw, err = io.ReadAll(lit)
		if err != nil {
			return Detail{}, fmt.Errorf("读取邮件内容失败: %w", err)
		}
	}

	detail := Detail{Summary: toSummary(msg, mailboxTarget{mailbox, mailboxLabel(mailbox)}, section)}
	if len(raw) == 0 {
		return detail, nil
	}
	parseBody(&detail, raw)
	if detail.Snippet == "" {
		detail.Snippet = makeSnippet(detail.Text)
	}
	// Codes come from the readable text only: raw HTML is full of hex colours
	// and CSS numbers that look like 6-digit codes.
	detail.Codes = findCodes(detail.Subject, detail.Text, htmlToText(detail.HTML))
	return detail, nil
}

func parseBody(detail *Detail, raw []byte) {
	mr, err := mail.CreateReader(bytes.NewReader(raw))
	if err != nil && mr == nil {
		detail.Text = string(raw)
		return
	}
	if mr == nil {
		return
	}
	defer mr.Close()

	var textBuf, htmlBuf strings.Builder
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		body, _ := io.ReadAll(io.LimitReader(p.Body, 4<<20))

		switch h := p.Header.(type) {
		case *mail.InlineHeader:
			ct, params, _ := h.ContentType()
			switch {
			case strings.HasPrefix(ct, "text/html"):
				if htmlBuf.Len() == 0 {
					htmlBuf.Write(body)
				}
			case strings.HasPrefix(ct, "text/plain"):
				if textBuf.Len() == 0 {
					textBuf.Write(body)
				}
			case strings.HasPrefix(ct, "image/"):
				name := params["name"]
				if name == "" {
					name = "image"
				}
				detail.Attachments = append(detail.Attachments, Attachment{
					Filename: name,
					MimeType: ct,
					Size:     len(body),
				})
			}
		case *mail.AttachmentHeader:
			name, _ := h.Filename()
			ct, _, _ := h.ContentType()
			if name == "" {
				name = "attachment"
			}
			detail.Attachments = append(detail.Attachments, Attachment{
				Filename: name,
				MimeType: ct,
				Size:     len(body),
			})
		}
	}

	detail.Text = textBuf.String()
	detail.HTML = sanitizer.Sanitize(htmlBuf.String())
	detail.RawHTML = false
	if detail.Text == "" && detail.HTML != "" {
		detail.Text = htmlToText(detail.HTML)
	}
}

// Batch fetches many accounts concurrently, preserving input order.
func (f *Fetcher) Batch(ctx context.Context, creds []Credentials, limit int, folder string, concurrency int) []FetchResult {
	if concurrency < 1 {
		concurrency = 4
	}
	if concurrency > len(creds) {
		concurrency = len(creds)
	}
	results := make([]FetchResult, len(creds))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, cred := range creds {
		wg.Add(1)
		go func(i int, cred Credentials) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			res, err := f.Latest(ctx, cred, limit, folder)
			if err != nil && res.Error == "" {
				res.Error = err.Error()
			}
			if res.Email == "" {
				res.Email = cred.Email
			}
			res.OK = res.Error == ""
			results[i] = res
		}(i, cred)
	}
	wg.Wait()
	return results
}
