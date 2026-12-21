package gmxpass

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

// Options controls one batch run.
type Options struct {
	// Suffix is appended to the old password to build the new one (e.g. "!Aa9").
	Suffix string
	// Delay is the pause between the HTTP steps of one account.
	Delay time.Duration
	// Timeout bounds every single HTTP request.
	Timeout time.Duration
	// Retries is the number of extra attempts after a transient failure.
	Retries int
}

// sidRe matches the sticky-session marker of rotating residential proxies,
// e.g. socks5://-region-HK-sid-MWqZCv4V-t-5:@hk-premium.1024proxy.io:3000.
// Replacing the value after `sid-` yields a fresh exit IP on the same proxy.
var sidRe = regexp.MustCompile(`(sid-)[A-Za-z0-9]+`)

// randomSID returns a short random session id.
func randomSID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "0"
	}
	return hex.EncodeToString(b)
}

// RotateSID returns the proxy with a fresh session id when it carries one.
// Proxies without `sid-` are returned unchanged, so a static proxy still works.
func RotateSID(proxy string) string {
	if !sidRe.MatchString(proxy) {
		return proxy
	}
	return sidRe.ReplaceAllString(proxy, "${1}"+randomSID())
}

// Result is the outcome of one account.
type Result struct {
	Email           string
	Old             string
	New             string
	PasswordChanged bool
	OK              bool
	Msg             string
	Detail          string
	Elapsed         float64
}

// NewPassword derives the new password from the old one: old + suffix, padded
// with "9" until it has at least 8 characters.
func NewPassword(old, suffix string) string {
	pwd := old + suffix
	for len(pwd) < 8 {
		pwd += "9"
	}
	return pwd
}

func errMsg(err error) string {
	if err == nil {
		return ""
	}
	if ce, ok := err.(*ClientError); ok {
		return ce.Msg
	}
	return err.Error()
}

func errDetail(err error) string {
	if err == nil {
		return ""
	}
	if ce, ok := err.(*ClientError); ok {
		return ce.Detail
	}
	return err.Error()
}

// ChangeAccount runs the full flow for one mailbox: login with the old
// password, change it, then verify the new password in a fresh session.
// proxyIdx picks the first proxy; retries rotate through the list.
func ChangeAccount(email, oldPassword string, proxies []string, proxyIdx int, opts Options) (res Result) {
	start := time.Now()
	suffix := opts.Suffix
	if suffix == "" {
		suffix = "!Aa9"
	}
	res = Result{
		Email: email,
		Old:   oldPassword,
		New:   NewPassword(oldPassword, suffix),
	}
	defer func() { res.Elapsed = time.Since(start).Seconds() }()

	attempts := opts.Retries + 1
	if attempts < 1 {
		attempts = 1
	}
	var lastErr error

	for attempt := 0; attempt < attempts; attempt++ {
		proxy := ""
		if len(proxies) > 0 {
			// Rotating residential proxies: a new sid gives a new exit IP, so
			// every attempt (and every account) uses a different session.
			proxy = RotateSID(proxies[(proxyIdx+attempt)%len(proxies)])
		}

		c := NewClient(email, proxy, opts.Delay, opts.Timeout)
		if _, err := c.Change(email, oldPassword, res.New); err == nil {
			res.PasswordChanged = true
			// Verify the new password in a fresh session. Rate limiting can
			// produce false alarms, so try up to three times.
			for v := 0; v < 3; v++ {
				if v > 0 {
					time.Sleep(opts.Delay * 2)
				}
				vc := NewClient(email, proxy, opts.Delay, opts.Timeout)
				if _, verr := vc.Login(email, res.New); verr == nil {
					res.OK = true
					res.Msg = "成功"
					return res
				} else {
					lastErr = verr
				}
			}
			res.Msg = "改密成功但新密码回验失败"
			res.Detail = errDetail(lastErr)
			return res
		} else {
			lastErr = err
			if ce, ok := err.(*ClientError); ok {
				// Wrong old password / rejected new password: retrying is useless.
				if ce.Kind == "change" && !strings.Contains(ce.Msg, "技术错误") {
					res.Msg = ce.Msg
					res.Detail = ce.Detail
					return res
				}
			}
		}

		if attempt < attempts-1 {
			wait := opts.Delay * 2 * time.Duration(attempt+1)
			if wait < 8*time.Second {
				wait = 8 * time.Second
			}
			time.Sleep(wait)
		}
	}

	res.Msg = errMsg(lastErr)
	res.Detail = errDetail(lastErr)
	return res
}
