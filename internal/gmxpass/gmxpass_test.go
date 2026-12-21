package gmxpass

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeCISS mimics the 1&1 Mail & Media account centre well enough for the
// client flow: login form -> myAccountOverview -> changePasswordLink ->
// passwordChange -> passwordChangedSuccessfully.
type fakeCISS struct {
	mu       sync.Mutex
	password map[string]string
	session  string
	calls    map[string]int
}

func newFakeCISS(t *testing.T, emails ...string) (*fakeCISS, *httptest.Server) {
	t.Helper()
	f := &fakeCISS{password: map[string]string{}, calls: map[string]int{}}
	for _, e := range emails {
		f.password[e] = "oldpass1"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/ciss", func(w http.ResponseWriter, r *http.Request) {
		f.count("/ciss")
		fmt.Fprint(w, `<html><body><form method="post" action="/login?service=ciss">`+
			`<input type="hidden" name="statistics" value="abc">`+
			`<input type="hidden" name="csrf" value="xyz">`+
			`<input name="username"><input type="password" name="password">`+
			`</form></body></html>`)
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		f.count("/login")
		_ = r.ParseForm()
		user, pass := r.Form.Get("username"), r.Form.Get("password")
		if r.Form.Get("statistics") == "" || r.Form.Get("csrf") == "" {
			http.Error(w, "missing hidden fields", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		want, ok := f.password[user]
		if ok && pass == want {
			f.session = user
		}
		f.mu.Unlock()
		if ok && pass == want {
			http.Redirect(w, r, "/myAccountOverview", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/login-failed", http.StatusFound)
	})
	mux.HandleFunc("/login-failed", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body><div class="error">Wrong password</div></body></html>`)
	})
	mux.HandleFunc("/myAccountOverview", func(w http.ResponseWriter, r *http.Request) {
		f.count("/myAccountOverview")
		fmt.Fprint(w, `<html><body><a href="/changePasswordLink?srttkn=overview">Change password</a></body></html>`)
	})
	mux.HandleFunc("/changePasswordLink", func(w http.ResponseWriter, r *http.Request) {
		f.count("/changePasswordLink")
		fmt.Fprint(w, `<html><body><form method="post" action="/passwordChange?1-1.-form&amp;srttkn=abc">`+
			`<input type="hidden" name="srttkn" value="abc">`+
			`<input type="password" name="currentPassword">`+
			`<input type="password" name="newPassword">`+
			`<input type="password" name="retypePassword">`+
			`<input type="submit" name="saveChanges" value="Save">`+
			`</form></body></html>`)
	})
	mux.HandleFunc("/passwordChange", func(w http.ResponseWriter, r *http.Request) {
		f.count("/passwordChange")
		_ = r.ParseForm()
		f.mu.Lock()
		user, want := f.session, f.password[f.session]
		f.mu.Unlock()
		cur, new1, new2 := r.Form.Get("currentPassword"), r.Form.Get("newPassword"), r.Form.Get("retypePassword")
		if user == "" || cur != want || new1 != new2 || len(new1) < 8 {
			fmt.Fprint(w, `<html><body><div class="error">Password not accepted</div></body></html>`)
			return
		}
		f.mu.Lock()
		f.password[user] = new1
		f.mu.Unlock()
		http.Redirect(w, r, "/passwordChangedSuccessfully", http.StatusFound)
	})
	mux.HandleFunc("/passwordChangedSuccessfully", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `<html><body>Password changed</body></html>`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return f, srv
}

func (f *fakeCISS) count(prefix string) {
	f.mu.Lock()
	f.calls[prefix]++
	f.mu.Unlock()
}

func (f *fakeCISS) passwordOf(email string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.password[email]
}

// pointAtFake redirects the package endpoints at the fake server for one test.
func pointAtFake(t *testing.T, srv *httptest.Server) {
	t.Helper()
	oldEntry, oldLogin := gmxCissEntry, gmxLoginURL
	oldMEntry, oldMLogin := mailcomEntry, mailcomLogin
	gmxCissEntry, gmxLoginURL = srv.URL+"/ciss", srv.URL+"/login"
	mailcomEntry, mailcomLogin = srv.URL+"/ciss", srv.URL+"/login"
	t.Cleanup(func() {
		gmxCissEntry, gmxLoginURL = oldEntry, oldLogin
		mailcomEntry, mailcomLogin = oldMEntry, oldMLogin
	})
}

func TestNewPassword(t *testing.T) {
	if got := NewPassword("abc12345", "!Aa9"); got != "abc12345!Aa9" {
		t.Fatalf("NewPassword = %q", got)
	}
	if got := NewPassword("abc", "!"); got != "abc!9999" {
		t.Fatalf("short password should be padded to 8 chars, got %q", got)
	}
}

func TestLoginAndChange(t *testing.T) {
	fake, srv := newFakeCISS(t, "alice@gmx.net")
	pointAtFake(t, srv)

	c := NewClient("alice@gmx.net", "", 0, 5*time.Second)
	if _, err := c.Login("alice@gmx.net", "oldpass1"); err != nil {
		t.Fatalf("login: %v", err)
	}
	if _, err := c.Login("alice@gmx.net", "wrongpass"); err == nil {
		t.Fatal("wrong password must fail")
	} else if ce, ok := err.(*ClientError); !ok || ce.Kind != "badcreds" {
		t.Fatalf("unexpected error: %v", err)
	}

	if _, err := c.Change("alice@gmx.net", "oldpass1", "newpass123"); err != nil {
		t.Fatalf("change: %v", err)
	}
	if got := fake.passwordOf("alice@gmx.net"); got != "newpass123" {
		t.Fatalf("password on server = %q", got)
	}
}

func TestChangeAccountResult(t *testing.T) {
	fake, srv := newFakeCISS(t, "bob@gmx.net")
	pointAtFake(t, srv)

	res := ChangeAccount("bob@gmx.net", "oldpass1", nil, 0, Options{Suffix: "!Aa9", Timeout: 5 * time.Second})
	if !res.OK || !res.PasswordChanged {
		t.Fatalf("expected success: %+v", res)
	}
	if res.New != "oldpass1!Aa9" {
		t.Fatalf("new password = %q", res.New)
	}
	if got := fake.passwordOf("bob@gmx.net"); got != "oldpass1!Aa9" {
		t.Fatalf("server password = %q", got)
	}
}

func TestChangeAccountWrongOldPassword(t *testing.T) {
	_, srv := newFakeCISS(t, "carol@gmx.net")
	pointAtFake(t, srv)

	res := ChangeAccount("carol@gmx.net", "not-the-password", nil, 0, Options{Suffix: "!Aa9", Timeout: 5 * time.Second})
	if res.OK || res.PasswordChanged {
		t.Fatalf("wrong old password must fail: %+v", res)
	}
	if !strings.Contains(res.Msg, "登录失败") {
		t.Fatalf("unexpected message: %q", res.Msg)
	}
}

func TestBlockedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"message":"blocked"}`)
	}))
	defer srv.Close()
	c := &Client{hc: &http.Client{Timeout: 5 * time.Second}, entry: srv.URL, loginURL: srv.URL + "/login"}
	_, err := c.Login("x@gmx.net", "y")
	if err == nil || !strings.Contains(err.Error(), "风控") {
		t.Fatalf("expected blocked error, got %v", err)
	}
}

func TestNormalizeProxy(t *testing.T) {
	cases := map[string]string{
		"":                            "",
		"1.2.3.4:8080":                "http://1.2.3.4:8080",
		"user:pass@1.2.3.4:8080":      "http://user:pass@1.2.3.4:8080",
		"1.2.3.4:8080:user:pass":      "socks5://user:pass@1.2.3.4:8080",
		"socks5h://user:pass@h:1080":  "socks5://user:pass@h:1080",
		"http://user:pass@proxy:3128": "http://user:pass@proxy:3128",
		"socks5://h:1080:u:p":         "socks5://u:p@h:1080",
	}
	for in, want := range cases {
		if got := normalizeProxy(in); got != want {
			t.Errorf("normalizeProxy(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEntryFor(t *testing.T) {
	if e, l := entryFor("a@mail.com"); !strings.Contains(e, "account.mail.com") || !strings.Contains(l, "login.mail.com") {
		t.Fatalf("mail.com endpoints: %s %s", e, l)
	}
	if e, l := entryFor("a@gmx.net"); !strings.Contains(e, "account-bs.gmx.com") || !strings.Contains(l, "login.gmx.com") {
		t.Fatalf("gmx endpoints: %s %s", e, l)
	}
}

func TestRotateSID(t *testing.T) {
	const tpl = "socks5://-region-HK-sid-MWqZCv4V-t-5:@hk-premium.1024proxy.io:3000"
	a := RotateSID(tpl)
	b := RotateSID(tpl)
	if a == tpl {
		t.Fatalf("sid not rotated: %q", a)
	}
	if a == b {
		t.Fatalf("two calls returned the same sid: %q", a)
	}
	// Everything except the sid must be preserved.
	for _, part := range []string{"socks5://-region-HK-sid-", "-t-5:@hk-premium.1024proxy.io:3000"} {
		if !strings.Contains(a, part) {
			t.Errorf("rotated proxy lost %q: %q", part, a)
		}
	}
	if strings.Contains(a, "MWqZCv4V") {
		t.Errorf("old sid still present: %q", a)
	}
	// Proxies without sid are untouched.
	if got := RotateSID("socks5://user:pass@1.2.3.4:1080"); got != "socks5://user:pass@1.2.3.4:1080" {
		t.Errorf("plain proxy changed: %q", got)
	}
}

func TestChangeAccountRotatesSIDPerAttempt(t *testing.T) {
	fake, srv := newFakeCISS(t, "sid@gmx.net")
	pointAtFake(t, srv)
	// Wrong old password: the flow ends after one attempt, but the proxy is
	// still rotated before use (no panic, result reported).
	res := ChangeAccount("sid@gmx.net", "wrong-one",
		[]string{"socks5://-region-HK-sid-OLD12345-t-5:@p.example:3000"}, 0,
		Options{Suffix: "!Aa9", Timeout: 5 * time.Second})
	if res.OK || res.PasswordChanged {
		t.Fatalf("unexpected success: %+v", res)
	}
	_ = fake
}
