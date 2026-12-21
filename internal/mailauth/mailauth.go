// Package mailauth turns a stored account into IMAP credentials for the right
// provider: Gmail authenticates with its app password, GMX / mail.com /
// WEB.DE with the account password, Outlook can additionally use Microsoft
// Graph (OAuth client id + refresh token, or a static access token).
package mailauth

import (
	"errors"
	"strings"

	"gmailmanager/internal/imapx"
	"gmailmanager/internal/provider"
	"gmailmanager/internal/secret"
	"gmailmanager/internal/store"
)

// Key normalises the provider stored on an account.
func Key(a store.Account) provider.Key {
	return provider.Key(store.NormalizeProvider(a.Provider))
}

// Resolve builds IMAP credentials for an account.
func Resolve(box *secret.Box, a store.Account) (imapx.Credentials, error) {
	key := Key(a)
	cred := imapx.Credentials{
		Email:    a.Email,
		Provider: key,
		Host:     a.IMAPHost,
		Port:     a.IMAPPort,
	}
	// Outlook with Graph credentials: fetch through Microsoft Graph, no IMAP
	// password needed. A client id + refresh token pair is preferred because
	// the access token is then refreshed automatically.
	if key == provider.Outlook {
		token, err := box.Decrypt(a.GraphToken)
		if err != nil {
			return imapx.Credentials{}, err
		}
		clientID, err := box.Decrypt(a.GraphClientID)
		if err != nil {
			return imapx.Credentials{}, err
		}
		refresh, err := box.Decrypt(a.GraphRefreshToken)
		if err != nil {
			return imapx.Credentials{}, err
		}
		cred.GraphToken = strings.TrimSpace(token)
		cred.GraphClientID = strings.TrimSpace(clientID)
		cred.GraphRefreshToken = strings.TrimSpace(refresh)
		if cred.HasGraph() {
			return cred, nil
		}
	}
	if key == provider.Gmail {
		appPass, err := box.Decrypt(a.AppPassword)
		if err != nil {
			return imapx.Credentials{}, err
		}
		if strings.TrimSpace(appPass) == "" {
			return imapx.Credentials{}, errors.New("该账号未配置应用专用密码")
		}
		cred.Secret = strings.ReplaceAll(appPass, " ", "")
		return cred, nil
	}

	pass, err := box.Decrypt(a.Password)
	if err != nil {
		return imapx.Credentials{}, err
	}
	if strings.TrimSpace(pass) == "" {
		// An imported account may only carry the credential in the app-password
		// column; use it as a fallback.
		fallback, ferr := box.Decrypt(a.AppPassword)
		if ferr != nil {
			return imapx.Credentials{}, ferr
		}
		pass = fallback
	}
	if strings.TrimSpace(pass) == "" {
		return imapx.Credentials{}, errors.New("该账号未配置密码")
	}
	cred.Secret = pass
	return cred, nil
}

// IsGmail reports whether an account belongs to Gmail.
func IsGmail(a store.Account) bool { return Key(a) == provider.Gmail }

// HasGraphToken reports whether the account should be fetched over Graph.
func HasGraphToken(a store.Account) bool {
	if Key(a) != provider.Outlook {
		return false
	}
	if strings.TrimSpace(a.GraphToken) != "" {
		return true
	}
	return strings.TrimSpace(a.GraphClientID) != "" && strings.TrimSpace(a.GraphRefreshToken) != ""
}

// MissingSecretMessage explains what is missing for an account.
func MissingSecretMessage(a store.Account) string {
	if IsGmail(a) {
		return "无应用专用密码"
	}
	if Key(a) == provider.Outlook {
		return "无 Graph 令牌或账号密码"
	}
	return "无账号密码"
}
