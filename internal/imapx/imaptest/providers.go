// Package imaptest helpers for the non-Gmail providers: German-style folder
// names without special-use flags, which is what GMX / mail.com / web.de
// actually advertise.
package imaptest

import (
	"time"

	"github.com/emersion/go-imap"
)

// GenericBoxes returns INBOX + Spam + Trash without special-use flags and with
// German folder names, mirroring GMX / mail.com / web.de.
func GenericBoxes() []*Mailbox {
	now := time.Now()
	return []*Mailbox{
		{
			Name:  "INBOX",
			Attrs: []string{imap.HasNoChildrenAttr},
			Messages: []*Message{
				{UID: 11, Date: now.Add(-2 * time.Hour), Body: TextMessage("GMX older", "a@example.com", now.Add(-2*time.Hour), "older body")},
				{UID: 12, Date: now.Add(-10 * time.Minute), Body: TextMessage("Ihr Bestätigungscode lautet 483920", "noreply@gmx.net", now.Add(-10*time.Minute), "验证码 483920，请勿泄露。")},
			},
		},
		{
			Name:  "Spam",
			Attrs: []string{imap.HasNoChildrenAttr},
			Messages: []*Message{
				{UID: 21, Date: now.Add(-5 * time.Minute), Body: TextMessage("Spam Angebot", "c@spam.example", now.Add(-5*time.Minute), "spam body")},
			},
		},
		{
			Name:  "Trash",
			Attrs: []string{imap.HasNoChildrenAttr},
			Messages: []*Message{
				{UID: 31, Date: now.Add(-72 * time.Hour), Body: TextMessage("Gelöschte Mail", "d@example.com", now.Add(-72*time.Hour), "trash body")},
			},
		},
	}
}
