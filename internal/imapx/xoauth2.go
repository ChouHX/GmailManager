package imapx

import (
	"errors"
	"strings"

	"github.com/emersion/go-sasl"
)

// xoauth2Client implements the XOAUTH2 SASL mechanism used by Outlook IMAP
// (Gmail accepts it as well):
//
//	base64("user=<email>\x01auth=Bearer <access token>\x01\x01")
type xoauth2Client struct {
	username string
	token    string
}

// newXOAuth2Client builds a SASL client for one mailbox.
func newXOAuth2Client(username, token string) sasl.Client {
	return &xoauth2Client{username: strings.TrimSpace(username), token: strings.TrimSpace(token)}
}

// Start returns the mechanism name and the initial client response.
func (c *xoauth2Client) Start() (string, []byte, error) {
	if c.username == "" || c.token == "" {
		return "", nil, errors.New("XOAUTH2 缺少用户名或访问令牌")
	}
	ir := "user=" + c.username + "\x01auth=Bearer " + c.token + "\x01\x01"
	return "XOAUTH2", []byte(ir), nil
}

// Next handles a server challenge: the server sends a base64 JSON error blob
// and expects an empty response, after which the command fails.
func (c *xoauth2Client) Next(challenge []byte) ([]byte, error) {
	return nil, errors.New("XOAUTH2 认证被拒绝: " + strings.TrimSpace(string(challenge)))
}
