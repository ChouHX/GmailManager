// Package gmxpass changes GMX / mail.com account passwords over the web
// account centre (1&1 Mail & Media Wicket CISS). Both providers share the same
// account centre, only the entry host differs.
//
// Flow:
//
//	GET  account.mail.com/ciss (or account-bs.gmx.com/ciss) -> login form + JSESSIONID
//	POST login.<domain>/login (service=ciss)                -> myAccountOverview
//	GET  .../changePasswordLink                             -> change page + srttkn
//	POST .../passwordChange?1-1.-form&srttkn=...            -> passwordChangedSuccessfully
package gmxpass

import (
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const ua = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// Account-centre endpoints. Variables (not constants) so tests can point the
// client at a local fake server.
var (
	gmxCissEntry = "https://account-bs.gmx.com/ciss"
	gmxLoginURL  = "https://login.gmx.com/login"
	mailcomEntry = "https://account.mail.com/ciss"
	mailcomLogin = "https://login.mail.com/login"
)

var (
	reInput      = regexp.MustCompile(`(?is)<input[^>]*>`)
	reName       = regexp.MustCompile(`(?i)\bname="([^"]+)"`)
	reValue      = regexp.MustCompile(`(?i)\bvalue="([^"]*)"`)
	reType       = regexp.MustCompile(`(?i)\btype="([^"]+)"`)
	reFormAction = regexp.MustCompile(`(?i)<form[^>]*\baction="([^"]*)"`)
	reChangeLink = regexp.MustCompile(`(?i)href="([^"]*changePasswordLink[^"]*)"`)
	reErrorText  = regexp.MustCompile(`(?is)class="[^"]*error[^"]*"[^>]*>([^<]{4,200})`)
)

// ClientError 携带面向用户的 message 和排障 detail。
type ClientError struct {
	Kind   string // blocked / badcreds / not_overview / form / change
	Msg    string
	Detail string
}

func (e *ClientError) Error() string { return e.Msg }

func emailDomain(email string) string {
	i := strings.LastIndex(email, "@")
	if i < 0 {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(email[i+1:]))
}

func isMailcom(email string) bool {
	dom := emailDomain(email)
	return dom == "mail.com" || strings.HasSuffix(dom, ".mail.com")
}

func entryFor(email string) (string, string) {
	if isMailcom(email) {
		return mailcomEntry, mailcomLogin
	}
	return gmxCissEntry, gmxLoginURL
}

// normalizeProxy 支持:
//
//	host:port                 -> http://host:port
//	user:pass@host:port       -> http://user:pass@host:port
//	host:port:user:pass       -> socks5://user:pass@host:port
//	scheme://host:port[:user:pass] / scheme://user:pass@host:port
func normalizeProxy(raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	low := strings.ToLower(p)
	if i := strings.Index(low, "://"); i >= 0 {
		scheme := strings.ToLower(p[:i])
		rest := p[i+3:]
		if scheme == "socks5h" {
			scheme = "socks5"
		}
		if !strings.Contains(rest, "@") {
			parts := strings.Split(rest, ":")
			if len(parts) == 4 {
				host, port, user, pwd := parts[0], parts[1], parts[2], parts[3]
				return scheme + "://" + user + ":" + pwd + "@" + host + ":" + port
			}
		}
		return scheme + "://" + rest
	}
	if strings.Contains(p, "@") {
		return "http://" + p
	}
	parts := strings.Split(p, ":")
	if len(parts) == 2 {
		return "http://" + p
	}
	if len(parts) == 4 {
		host, port, user, pwd := parts[0], parts[1], parts[2], parts[3]
		return "socks5://" + user + ":" + pwd + "@" + host + ":" + port
	}
	return p
}

func resolve(base, ref string) string {
	b, err := url.Parse(base)
	if err != nil {
		return ref
	}
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

func parseHidden(body string) map[string]string {
	out := map[string]string{}
	for _, tag := range reInput.FindAllString(body, -1) {
		t := reType.FindStringSubmatch(tag)
		if t == nil || !strings.EqualFold(t[1], "hidden") {
			continue
		}
		n := reName.FindStringSubmatch(tag)
		if n == nil {
			continue
		}
		val := ""
		if v := reValue.FindStringSubmatch(tag); v != nil {
			val = html.UnescapeString(v[1])
		}
		out[n[1]] = val
	}
	return out
}

func passwordFieldNames(body string) []string {
	var out []string
	for _, tag := range reInput.FindAllString(body, -1) {
		t := reType.FindStringSubmatch(tag)
		if t == nil || !strings.EqualFold(t[1], "password") {
			continue
		}
		if n := reName.FindStringSubmatch(tag); n != nil {
			out = append(out, n[1])
		}
	}
	return out
}

func extractError(body string) string {
	if m := reErrorText.FindStringSubmatch(body); m != nil {
		s := strings.TrimSpace(html.UnescapeString(m[1]))
		if len(s) > 0 {
			return s
		}
	}
	if strings.Contains(body, "OOOOPS") || strings.Contains(body, "Technical problems") {
		return "GMX/mail.com 返回技术错误 (可能触发限流, 稍后重试)"
	}
	return ""
}

func truncate(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// Client 绑定一个独立 CookieJar, 对应一个账号会话。
type Client struct {
	hc       *http.Client
	entry    string
	loginURL string
	delay    time.Duration
}

func NewClient(email, proxy string, delay, timeout time.Duration) *Client {
	entry, login := entryFor(email)
	jar, _ := cookiejar.New(nil)
	tr := &http.Transport{}
	if p := normalizeProxy(proxy); p != "" {
		if u, err := url.Parse(p); err == nil {
			tr.Proxy = http.ProxyURL(u)
		}
	}
	return &Client{
		hc:       &http.Client{Jar: jar, Transport: tr, Timeout: timeout},
		entry:    entry,
		loginURL: login,
		delay:    delay,
	}
}

func (c *Client) sleep() {
	if c.delay > 0 {
		time.Sleep(c.delay)
	}
}

func (c *Client) do(method, target, referer string, form url.Values) (*http.Response, string, error) {
	var rdr io.Reader
	if form != nil {
		rdr = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, target, rdr)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/avif,image/webp,*/*;q=0.8")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	b, rerr := io.ReadAll(resp.Body)
	body := string(b)
	if rerr != nil {
		return resp, body, rerr
	}
	if resp.StatusCode == 403 || resp.StatusCode == 429 ||
		strings.Contains(body, `"message":"blocked"`) {
		return resp, body, &ClientError{
			Kind:   "blocked",
			Msg:    "触发风控 (HTTP " + strconv.Itoa(resp.StatusCode) + " blocked)",
			Detail: truncate(body, 200),
		}
	}
	return resp, body, nil
}

func (c *Client) get(target, referer string) (*http.Response, string, error) {
	return c.do(http.MethodGet, target, referer, nil)
}

func (c *Client) postForm(target string, form url.Values, referer string) (*http.Response, string, error) {
	return c.do(http.MethodPost, target, referer, form)
}

// Login 登录 CISS 账号中心, 返回 myAccountOverview 的最终 URL。
func (c *Client) Login(email, password string) (string, error) {
	resp, body, err := c.get(c.entry, "")
	if err != nil {
		return "", err
	}
	fields := parseHidden(body)
	if _, ok := fields["statistics"]; !ok {
		return "", &ClientError{
			Kind:   "form",
			Msg:    "未能获取登录表单",
			Detail: fmt.Sprintf("status=%d url=%s", resp.StatusCode, resp.Request.URL),
		}
	}
	fields["username"] = email
	fields["password"] = password
	form := url.Values{}
	for k, v := range fields {
		form.Set(k, v)
	}

	loginURL := c.loginURL
	if m := reFormAction.FindStringSubmatch(body); m != nil {
		if act := strings.TrimSpace(html.UnescapeString(m[1])); act != "" {
			loginURL = resolve(resp.Request.URL.String(), act)
		}
	}

	c.sleep()
	r2, b2, err := c.postForm(loginURL, form, resp.Request.URL.String())
	if err != nil {
		return "", err
	}
	final := r2.Request.URL.String()
	if !strings.Contains(final, "myAccountOverview") {
		if strings.Contains(final, "login-failed") {
			return "", &ClientError{Kind: "badcreds", Msg: "登录失败 (账号或密码错误)", Detail: final}
		}
		return "", &ClientError{
			Kind:   "not_overview",
			Msg:    "登录后未进入账号中心",
			Detail: fmt.Sprintf("%s len=%d", final, len(b2)),
		}
	}
	return final, nil
}

// Change 执行改密: 登录 -> 打开改密页 -> 提交表单。成功返回最终 URL。
func (c *Client) Change(email, oldPassword, newPassword string) (string, error) {
	overviewURL, err := c.Login(email, oldPassword)
	if err != nil {
		return "", err
	}

	_, overviewHTML, err := c.get(overviewURL, "")
	if err != nil {
		return "", err
	}
	m := reChangeLink.FindStringSubmatch(overviewHTML)
	if m == nil {
		return "", &ClientError{
			Kind:   "form",
			Msg:    "账号页里找不到改密入口",
			Detail: fmt.Sprintf("len=%d", len(overviewHTML)),
		}
	}
	target := resolve(overviewURL, html.UnescapeString(m[1]))

	c.sleep()
	pr, pageHTML, err := c.get(target, overviewURL)
	if err != nil {
		return "", err
	}
	pageURL := pr.Request.URL.String()

	names := passwordFieldNames(pageHTML)
	if len(names) < 3 {
		return "", &ClientError{
			Kind:   "form",
			Msg:    "改密页未加载出表单",
			Detail: fmt.Sprintf("url=%s len=%d pwdFields=%d status=%d", pageURL, len(pageHTML), len(names), pr.StatusCode),
		}
	}

	submit := url.Values{}
	for k, v := range parseHidden(pageHTML) {
		submit.Set(k, v)
	}
	for _, n := range names {
		low := strings.ToLower(n)
		switch {
		case strings.Contains(low, "current"):
			submit.Set(n, oldPassword)
		case strings.Contains(low, "retype"):
			submit.Set(n, newPassword)
		case strings.Contains(low, "new"):
			submit.Set(n, newPassword)
		}
	}
	submit.Set("saveChanges", "x")

	fm := reFormAction.FindStringSubmatch(pageHTML)
	if fm == nil {
		return "", &ClientError{Kind: "form", Msg: "改密表单缺少 action"}
	}
	action := resolve(pageURL, html.UnescapeString(fm[1]))

	c.sleep()
	r2, b2, err := c.postForm(action, submit, pageURL)
	if err != nil {
		return "", err
	}
	final := r2.Request.URL.String()
	if !strings.Contains(final, "passwordChangedSuccessfully") {
		reason := extractError(b2)
		if reason == "" {
			reason = "改密失败"
		}
		return "", &ClientError{Kind: "change", Msg: reason, Detail: final}
	}
	return final, nil
}

// VerifyLogin 用全新会话验证账密是否可登录 (不改密)。
func VerifyLogin(email, password, proxy string, delay, timeout time.Duration) bool {
	c := NewClient(email, proxy, delay, timeout)
	_, err := c.Login(email, password)
	return err == nil
}
