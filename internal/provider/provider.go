// Package provider describes the mail back-ends the manager can fetch from.
//
// Gmail, GMX, mail.com and web.de all expose IMAP over TLS, but they differ in
// server host names, folder names and the credential that must be used. This
// package is the single place holding that knowledge so the fetcher, the API
// and the UI all agree on the same list.
package provider

import "strings"

// Key identifies a mail provider. It is stored on every account row and used
// as the tab key in the UI.
type Key string

const (
	Gmail   Key = "gmail"
	GMX     Key = "gmx"
	MailCom Key = "mailcom"
	WebDe   Key = "webde"
)

// DefaultPort is the implicit TLS IMAP port used by every supported provider.
const DefaultPort = 993

// Definition is the static description of one provider.
type Definition struct {
	Key   Key    `json:"key"`
	Label string `json:"label"` // full name shown in tabs
	Short string `json:"short"` // short name for narrow screens
	// Host is the most common IMAP host (documentation / settings page).
	Host string `json:"host"`
	Port int    `json:"port"`
	// PasswordLabel explains which password is required for IMAP.
	PasswordLabel string `json:"passwordLabel"`
	// Hint is a short set-up reminder shown next to the tab.
	Hint string `json:"hint"`
}

// All returns every provider in display order.
func All() []Definition {
	return []Definition{
		{
			Key:           Gmail,
			Label:         "Gmail",
			Short:         "Gmail",
			Host:          "imap.gmail.com",
			Port:          DefaultPort,
			PasswordLabel: "应用专用密码",
			Hint:          "Gmail 需开启两步验证并使用 16 位应用专用密码登录 IMAP。",
		},
		{
			Key:           GMX,
			Label:         "GMX",
			Short:         "GMX",
			Host:          "imap.gmx.net",
			Port:          DefaultPort,
			PasswordLabel: "账号密码",
			Hint:          "GMX 需在设置中开启 IMAP/POP3 访问，使用账号密码登录（gmx.com/.us 走 imap.gmx.com）。",
		},
		{
			Key:           MailCom,
			Label:         "Mail.com",
			Short:         "Mail",
			Host:          "imap.mail.com",
			Port:          DefaultPort,
			PasswordLabel: "账号密码",
			Hint:          "mail.com 需在 Settings → POP3 & IMAP 勾选开启外部访问，使用账号密码登录。",
		},
		{
			Key:           WebDe,
			Label:         "WEB.DE",
			Short:         "WEB.DE",
			Host:          "imap.web.de",
			Port:          DefaultPort,
			PasswordLabel: "账号密码",
			Hint:          "WEB.DE 需在设置中开启 IMAP 访问，使用账号密码登录。",
		},
	}
}

// Keys returns every provider key in display order.
func Keys() []Key {
	defs := All()
	out := make([]Key, 0, len(defs))
	for _, d := range defs {
		out = append(out, d.Key)
	}
	return out
}

// Lookup returns the definition of a provider key.
func Lookup(key Key) (Definition, bool) {
	for _, d := range All() {
		if d.Key == key {
			return d, true
		}
	}
	return Definition{}, false
}

// Valid reports whether key is a known provider.
func Valid(key Key) bool {
	_, ok := Lookup(key)
	return ok
}

// Get returns the definition of a provider key, falling back to Gmail so a
// legacy account without a stored key keeps working.
func Get(key Key) Definition {
	if d, ok := Lookup(key); ok {
		return d
	}
	d, _ := Lookup(Gmail)
	return d
}

// Domain returns the lower-cased part after the last '@'.
func Domain(email string) string {
	email = strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return ""
	}
	return email[at+1:]
}

// Detect guesses the provider from a mailbox address. It returns "" when the
// domain is not one of the supported providers.
func Detect(email string) Key {
	d := Domain(email)
	switch {
	case d == "gmail.com", d == "googlemail.com":
		return Gmail
	case d == "gmx", strings.HasPrefix(d, "gmx."):
		return GMX
	case d == "mail.com":
		return MailCom
	case d == "web.de":
		return WebDe
	}
	return ""
}

// DetectOr returns the detected provider, or fallback when the domain is
// unknown.
func DetectOr(email string, fallback Key) Key {
	if k := Detect(email); k != "" {
		return k
	}
	return fallback
}

// Endpoint is one IMAP server address.
type Endpoint struct {
	Host string
	Port int
}

// Endpoints returns the IMAP servers to try for a mailbox, most likely first.
// Multiple entries are only used for GMX, whose European and US domains live
// on different hosts.
func Endpoints(key Key, email string) []Endpoint {
	port := DefaultPort
	switch key {
	case Gmail:
		return []Endpoint{{Host: "imap.gmail.com", Port: port}}
	case GMX:
		d := Domain(email)
		if strings.HasSuffix(d, ".com") || strings.HasSuffix(d, ".us") {
			return []Endpoint{
				{Host: "imap.gmx.com", Port: port},
				{Host: "imap.gmx.net", Port: port},
			}
		}
		return []Endpoint{
			{Host: "imap.gmx.net", Port: port},
			{Host: "imap.gmx.com", Port: port},
		}
	case MailCom:
		return []Endpoint{{Host: "imap.mail.com", Port: port}}
	case WebDe:
		return []Endpoint{{Host: "imap.web.de", Port: port}}
	}
	return nil
}

// MailboxCandidates lists the folder names to look for when a server does not
// advertise its special-use flags. Order matters: the first existing folder is
// used.
func MailboxCandidates(key Key) (spam, trash []string) {
	switch key {
	case Gmail:
		return []string{"[Gmail]/Spam", "[Google Mail]/Spam", "Spam", "Junk"},
			[]string{"[Gmail]/Trash", "[Google Mail]/Trash", "Trash", "Deleted Messages"}
	case GMX:
		return []string{"Spam", "Spamverdacht", "Junk"},
			[]string{"Trash", "Deleted Messages", "Gelöscht", "Papierkorb"}
	case MailCom:
		return []string{"Spam", "Junk", "Spamverdacht"},
			[]string{"Trash", "Deleted Messages", "Deleted", "Gelöscht", "Papierkorb"}
	case WebDe:
		return []string{"Spam", "Spamverdacht", "Junk", "Unerwünscht"},
			[]string{"Trash", "Deleted Messages", "Gelöscht", "Papierkorb"}
	}
	return []string{"Spam", "Junk"}, []string{"Trash", "Deleted Messages"}
}
