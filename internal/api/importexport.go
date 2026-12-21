package api

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"gmailmanager/internal/provider"
	"gmailmanager/internal/store"
	"gmailmanager/internal/totp"
)

// ---------- export ----------

// exportAccounts loads the requested accounts (or the whole pool).
func (s *Server) exportAccounts(r *http.Request) ([]store.Account, error) {
	if idsParam := r.URL.Query().Get("ids"); idsParam != "" {
		var ids []int64
		for _, part := range strings.Split(idsParam, ",") {
			if v, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil {
				ids = append(ids, v)
			}
		}
		return s.store.GetMany(r.Context(), ids)
	}
	var accounts []store.Account
	page := 1
	for {
		items, total, err := s.store.List(r.Context(), store.ListParams{Page: page, PageSize: 200})
		if err != nil {
			return nil, err
		}
		accounts = append(accounts, items...)
		if len(accounts) >= total || len(items) == 0 {
			break
		}
		page++
	}
	return accounts, nil
}

// handleExport writes the credentials of the selected accounts as text. The
// format matches what the import expects for that provider: Gmail keeps the
// four-column `邮箱----密码----2FA----应用密码` layout, Outlook uses
// `邮箱----密码----ClientID----RefreshToken` (or two columns without OAuth),
// the others use the two-column `邮箱----密码` layout.
func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.exportAccounts(r)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	gmail, other := splitByProvider(accounts)
	var b strings.Builder
	// Non-Gmail providers export the two-column `账号----密码` layout, Gmail
	// keeps the four-column layout. Import auto-detects from the domain, so a
	// mixed pool round-trips without any header line.
	for _, a := range other {
		if provider.Key(store.NormalizeProvider(a.Provider)) == provider.Outlook {
			clientID, _ := s.box.Decrypt(a.GraphClientID)
			refresh, _ := s.box.Decrypt(a.GraphRefreshToken)
			if strings.TrimSpace(clientID) != "" && strings.TrimSpace(refresh) != "" {
				password, _ := s.box.Decrypt(a.Password)
				b.WriteString(strings.Join([]string{a.Email, password, clientID, refresh}, "----"))
				b.WriteString("\n")
				continue
			}
		}
		b.WriteString(a.Email + "----" + s.exportSecret(a))
		b.WriteString("\n")
	}
	for _, a := range gmail {
		password, _ := s.box.Decrypt(a.Password)
		totpSecret, _ := s.box.Decrypt(a.TOTPSecret)
		appPassword, _ := s.box.Decrypt(a.AppPassword)
		b.WriteString(store.FormatExportLine(a.Email, password, totpSecret, appPassword))
		b.WriteString("\n")
	}
	filename := "accounts-" + time.Now().Format("20060102-150405") + ".txt"
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, b.String())
}

// exportSecret returns the decrypted password a provider actually uses for
// IMAP: the app password for Gmail, the account password for the others.
func (s *Server) exportSecret(a store.Account) string {
	if provider.Key(store.NormalizeProvider(a.Provider)) == provider.Gmail {
		app, _ := s.box.Decrypt(a.AppPassword)
		return app
	}
	if pass, err := s.box.Decrypt(a.Password); err == nil && strings.TrimSpace(pass) != "" {
		return pass
	}
	if app, err := s.box.Decrypt(a.AppPassword); err == nil && strings.TrimSpace(app) != "" {
		return app
	}
	// Outlook accounts that only carry a Graph token export it instead.
	token, _ := s.box.Decrypt(a.GraphToken)
	return token
}

func splitByProvider(accounts []store.Account) (gmail, other []store.Account) {
	for _, a := range accounts {
		if provider.Key(store.NormalizeProvider(a.Provider)) == provider.Gmail {
			gmail = append(gmail, a)
		} else {
			other = append(other, a)
		}
	}
	return gmail, other
}

// ---------- import ----------

type importReq struct {
	Content   string `json:"content"`
	Overwrite bool   `json:"overwrite"`
	SkipBad   bool   `json:"skipBad"`
	// Provider optionally forces the target provider. Empty means detect per
	// line from the mailbox domain (falling back to Gmail).
	Provider string `json:"provider"`
	// Note is written to every imported account, so a batch can be labelled
	// (e.g. "2026-01 采购批次"). It also works as a plain import label.
	Note string `json:"note"`
}

type importRowResult struct {
	Email    string `json:"email"`
	Provider string `json:"provider"`
	Status   string `json:"status"`
	Message  string `json:"message"`
}

// importCreds is one parsed credential row.
type importCreds struct {
	Email       string
	Password    string
	TOTPSecret  string
	AppPassword string
	// GraphClientID / GraphRefreshToken are the fourth-column pair for Outlook
	// rows (邮箱----密码----ClientID----RefreshToken).
	GraphClientID     string
	GraphRefreshToken string
	// Provider is the forced provider (empty = detect).
	Provider string

	shown string
}

func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	var req importReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	forced := strings.TrimSpace(strings.ToLower(req.Provider))
	if forced != "" && !provider.Valid(provider.Key(forced)) {
		writeErr(w, http.StatusBadRequest, "不支持的邮箱服务商")
		return
	}

	lines := strings.Split(strings.ReplaceAll(req.Content, "\r\n", "\n"), "\n")
	var (
		created, updated, skipped, failed int
		rows                              []importRowResult
	)
	for _, line := range lines {
		trimmed := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		creds, msg := parseImportRow(line, forced)
		if msg != "" {
			failed++
			rows = append(rows, importRowResult{
				Email: truncateLine(line), Provider: forced, Status: "failed", Message: msg,
			})
			continue
		}
		if !validEmail(creds.Email) {
			failed++
			rows = append(rows, importRowResult{
				Email: creds.Email, Provider: creds.Provider, Status: "failed", Message: "邮箱格式不正确",
			})
			continue
		}
		key, _ := resolveProvider(creds.Provider, creds.Email)
		acc := store.Account{Email: creds.Email, Provider: string(key), Note: strings.TrimSpace(req.Note)}
		var err error
		if acc.Password, err = s.box.Encrypt(creds.Password); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if acc.TOTPSecret, err = s.box.Encrypt(totp.Normalize(creds.TOTPSecret)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if acc.AppPassword, err = s.box.Encrypt(strings.ReplaceAll(creds.AppPassword, " ", "")); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if acc.GraphClientID, err = s.box.Encrypt(strings.TrimSpace(creds.GraphClientID)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if acc.GraphRefreshToken, err = s.box.Encrypt(strings.TrimSpace(creds.GraphRefreshToken)); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		inserted, err := s.store.Upsert(r.Context(), acc, req.Overwrite)
		if err != nil {
			failed++
			rows = append(rows, importRowResult{
				Email: creds.Email, Provider: string(key), Status: "failed", Message: err.Error(),
			})
			continue
		}
		switch {
		case inserted:
			created++
			msg := "已新增"
			if key == provider.Gmail && creds.AppPassword == "" {
				msg = "已新增（缺少应用专用密码，无法取件）"
			}
			rows = append(rows, importRowResult{
				Email: creds.Email, Provider: string(key), Status: "created", Message: msg,
			})
		case req.Overwrite:
			updated++
			rows = append(rows, importRowResult{
				Email: creds.Email, Provider: string(key), Status: "updated", Message: "已更新",
			})
		default:
			skipped++
			rows = append(rows, importRowResult{
				Email: creds.Email, Provider: string(key), Status: "skipped", Message: "已存在，跳过",
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"created": created,
		"updated": updated,
		"skipped": skipped,
		"failed":  failed,
		"rows":    rows,
	})
}

// parseImportRow understands both credential layouts:
//
//	账号----密码                                     (GMX / mail.com / web.de)
//	邮箱----密码----2FA密钥----应用专用密码            (Gmail)
//
// A forced provider decides which layout is expected; otherwise the domain
// of the address decides, and the four-column form is accepted for any
// provider when five or more fields are present.
func parseImportRow(line, forced string) (importCreds, string) {
	plain, simplePass, plainOK := store.ParseSimpleLine(line)
	fields, fullOK := store.ParseImportLine(line)
	if forced != "" {
		key := provider.Key(forced)
		switch key {
		case provider.Gmail:
			if !fullOK {
				return importCreds{}, "格式不正确，应为 邮箱----密码----2FA密钥----应用专用密码"
			}
			return importCreds{
				Email: fields[0], Password: fields[1], TOTPSecret: fields[2], AppPassword: fields[3],
				Provider: forced,
			}, ""
		case provider.Outlook:
			if fullOK {
				return importCreds{
					Email: fields[0], Password: fields[1],
					GraphClientID: fields[2], GraphRefreshToken: fields[3],
					Provider: forced,
				}, ""
			}
			if !plainOK {
				return importCreds{}, "格式不正确，应为 邮箱----密码----ClientID----RefreshToken"
			}
			return importCreds{Email: plain, Password: simplePass, Provider: forced}, ""
		}
		if !plainOK {
			return importCreds{}, "格式不正确，应为 账号----密码"
		}
		return importCreds{Email: plain, Password: simplePass, Provider: forced}, ""
	}

	// No forced provider: prefer the detected one. Unknown domains still import
	// as Gmail so legacy pools keep working; the domain is simply not one of the
	// providers with a dedicated tab.
	detected := ""
	if plainOK {
		detected = string(provider.Detect(plain))
	} else if fullOK {
		detected = string(provider.Detect(fields[0]))
	}
	if detected != "" && detected != string(provider.Gmail) {
		if detected == string(provider.Outlook) && fullOK {
			// Outlook rows carry the OAuth pair in the last two columns:
			// 邮箱----密码----ClientID----RefreshToken.
			return importCreds{
				Email: fields[0], Password: fields[1],
				GraphClientID: fields[2], GraphRefreshToken: fields[3],
				Provider: detected,
			}, ""
		}
		if !plainOK {
			return importCreds{}, "格式不正确，应为 账号----密码 或 邮箱----密码----ClientID----RefreshToken"
		}
		return importCreds{Email: plain, Password: simplePass, Provider: detected}, ""
	}
	if fullOK {
		return importCreds{
			Email: fields[0], Password: fields[1], TOTPSecret: fields[2], AppPassword: fields[3],
			Provider: string(provider.DetectOr(fields[0], provider.Gmail)),
		}, ""
	}
	if plainOK {
		// Two-column row on an unknown domain: keep it as Gmail so the row is not
		// lost, the UI flags the missing app password.
		return importCreds{Email: plain, Password: simplePass, Provider: string(provider.Gmail)}, ""
	}
	return importCreds{}, "格式不正确，应为 账号----密码 或 邮箱----密码----2FA密钥----应用专用密码（Outlook：邮箱----密码----ClientID----RefreshToken）"
}
