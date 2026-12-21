package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"gmailmanager/internal/gmxpass"
	"gmailmanager/internal/provider"
	"gmailmanager/internal/store"
)

// Defaults and limits for the batch password change job.
const (
	pwDefaultSuffix       = "!Aa9"
	pwDefaultThreads      = 1
	pwDefaultDelaySeconds = 5
	pwDefaultTimeoutSecs  = 40
	pwDefaultRetries      = 2
	pwMaxThreads          = 8
	pwMaxRetries          = 5
	pwMaxAccountsPerJob   = 2000
	pwMaxProxies          = 500
	pwJobHistory          = 20
	pwJobItemStateQueued  = "queued"
	pwJobItemStateRunning = "running"
	pwJobItemStateOK      = "ok"
	pwJobItemStatePending = "pending"
	pwJobItemStateFailed  = "failed"
	pwJobStateRunning     = "running"
	pwJobStateDone        = "done"
	pwJobStateCanceled    = "canceled"
	pwJobMaxMessageRunes  = 200
	pwJobMaxDetailRunes   = 300
)

// pwChangeAccount performs the change for one account; swapped in tests.
var pwChangeAccount = gmxpass.ChangeAccount

// passwordChangeReq is the body of POST /api/password-change.
type passwordChangeReq struct {
	// IDs selects the accounts. Empty means every account of Provider.
	IDs      []int64 `json:"ids"`
	Provider string  `json:"provider"`
	// Suffix is appended to the old password: new = old + suffix.
	Suffix string `json:"suffix"`
	// Threads is the number of accounts processed concurrently (1..8).
	Threads int `json:"threads"`
	// DelaySeconds is the pause between HTTP steps of one account.
	DelaySeconds float64 `json:"delaySeconds"`
	// TimeoutSeconds bounds one HTTP request.
	TimeoutSeconds float64 `json:"timeoutSeconds"`
	// Retries is the number of extra attempts on transient failures.
	Retries int `json:"retries"`
	// Proxies are assigned to accounts by index (round robin); empty = direct.
	Proxies []string `json:"proxies"`
}

// pwJobItem is one account row of a job.
type pwJobItem struct {
	AccountID int64  `json:"accountId"`
	Email     string `json:"email"`
	Status    string `json:"status"` // queued | running | ok | pending | failed
	Message   string `json:"message"`
	Detail    string `json:"detail,omitempty"`
}

// pwTarget is one account queued for the worker pool.
type pwTarget struct {
	item   int
	id     int64
	email  string
	oldPwd string
	prox   int
}

// pwJob tracks a batch password change. All fields are guarded by the server
// job mutex (s.pwMu).
type pwJob struct {
	ID         string
	State      string
	Provider   string
	Total      int
	Done       int
	OK         int
	Pending    int
	Failed     int
	Items      []pwJobItem
	StartedAt  int64
	FinishedAt int64
	canceled   bool
}

// pwJobView is the JSON shape returned by the status endpoint.
type pwJobView struct {
	ID         string      `json:"id"`
	State      string      `json:"state"`
	Provider   string      `json:"provider"`
	Total      int         `json:"total"`
	Done       int         `json:"done"`
	OK         int         `json:"ok"`
	Pending    int         `json:"pending"`
	Failed     int         `json:"failed"`
	Items      []pwJobItem `json:"items"`
	StartedAt  int64       `json:"startedAt"`
	FinishedAt int64       `json:"finishedAt"`
}

// pwJobSummary is one row of GET /api/password-change.
type pwJobSummary struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	Provider   string `json:"provider"`
	Total      int    `json:"total"`
	Done       int    `json:"done"`
	OK         int    `json:"ok"`
	Pending    int    `json:"pending"`
	Failed     int    `json:"failed"`
	StartedAt  int64  `json:"startedAt"`
	FinishedAt int64  `json:"finishedAt"`
}

func truncateRunesStr(s string, n int) string {
	r := []rune(strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\t", " "))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n])
}

func newJobID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return time.Now().Format("20060102150405")
	}
	return hex.EncodeToString(b)
}

// POST /api/password-change — start a batch password change for GMX
// and mail.com accounts.
func (s *Server) handlePasswordChangeStart(w http.ResponseWriter, r *http.Request) {
	var req passwordChangeReq
	if err := readJSON(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	req.Provider = strings.ToLower(strings.TrimSpace(req.Provider))
	if len(req.IDs) == 0 && req.Provider == "" {
		writeErr(w, http.StatusBadRequest, "请选择账号或指定服务商")
		return
	}
	if req.Provider != "" && req.Provider != string(provider.GMX) && req.Provider != string(provider.MailCom) {
		writeErr(w, http.StatusBadRequest, "批量改密仅支持 GMX 与 Mail.com 账号")
		return
	}
	if len(req.IDs) > pwMaxAccountsPerJob {
		writeErr(w, http.StatusBadRequest, "单次最多处理 2000 个账号")
		return
	}

	// Resolve the accounts to change.
	var (
		accounts []store.Account
		err      error
	)
	if len(req.IDs) > 0 {
		accounts, err = s.store.GetMany(r.Context(), req.IDs)
	} else {
		accounts, err = s.store.AllAccounts(r.Context(), req.Provider)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(accounts) == 0 {
		writeErr(w, http.StatusBadRequest, "没有可改密的账号")
		return
	}

	// Tunables.
	suffix := strings.TrimSpace(req.Suffix)
	if suffix == "" {
		suffix = pwDefaultSuffix
	}
	if len([]rune(suffix)) > 32 {
		writeErr(w, http.StatusBadRequest, "新密码后缀过长（最多 32 字）")
		return
	}
	threads := req.Threads
	if threads <= 0 {
		threads = pwDefaultThreads
	}
	if threads > pwMaxThreads {
		threads = pwMaxThreads
	}
	delay := req.DelaySeconds
	if delay <= 0 {
		delay = pwDefaultDelaySeconds
	}
	if delay > 300 {
		delay = 300
	}
	timeout := req.TimeoutSeconds
	if timeout <= 0 {
		timeout = pwDefaultTimeoutSecs
	}
	if timeout > 300 {
		timeout = 300
	}
	retries := req.Retries
	if retries < 0 {
		retries = 0
	}
	if retries > pwMaxRetries {
		retries = pwMaxRetries
	}
	var proxies []string
	for _, p := range req.Proxies {
		if p = strings.TrimSpace(p); p != "" {
			proxies = append(proxies, p)
		}
	}
	if len(proxies) > pwMaxProxies {
		proxies = proxies[:pwMaxProxies]
	}

	// Build the job items. Credentials are decrypted up front: the job runs
	// after the request context is gone.
	// Provider label of the job: explicit, or derived from a homogeneous
	// selection (used by the UI to restore the job after a tab switch).
	jobProvider := req.Provider
	if jobProvider == "" && len(accounts) > 0 {
		first := store.NormalizeProvider(accounts[0].Provider)
		jobProvider = first
		for _, a := range accounts[1:] {
			if store.NormalizeProvider(a.Provider) != first {
				jobProvider = ""
				break
			}
		}
	}
	job := &pwJob{
		ID:        newJobID(),
		State:     pwJobStateRunning,
		Provider:  jobProvider,
		Items:     make([]pwJobItem, 0, len(accounts)),
		StartedAt: time.Now().Unix(),
	}
	var targets []pwTarget
	for _, a := range accounts {
		item := pwJobItem{AccountID: a.ID, Email: a.Email, Status: pwJobItemStateQueued}
		if key := provider.Key(store.NormalizeProvider(a.Provider)); key != provider.GMX && key != provider.MailCom {
			item.Status = pwJobItemStateFailed
			item.Message = "仅支持 GMX 与 Mail.com 账号"
			job.Failed++
			job.Done++
			job.Items = append(job.Items, item)
			continue
		}
		pass, derr := s.box.Decrypt(a.Password)
		if derr != nil || strings.TrimSpace(pass) == "" {
			item.Status = pwJobItemStateFailed
			item.Message = "未配置账号密码"
			job.Failed++
			job.Done++
			job.Items = append(job.Items, item)
			continue
		}
		job.Items = append(job.Items, item)
		targets = append(targets, pwTarget{item: len(job.Items) - 1, id: a.ID, email: a.Email, oldPwd: pass, prox: len(targets)})
	}
	job.Total = len(job.Items)
	if len(targets) == 0 {
		writeErr(w, http.StatusBadRequest, "所选账号中没有可改密的 GMX / Mail.com 账号")
		return
	}

	opts := gmxpass.Options{
		Suffix:  suffix,
		Delay:   time.Duration(delay * float64(time.Second)),
		Timeout: time.Duration(timeout * float64(time.Second)),
		Retries: retries,
	}

	s.pwMu.Lock()
	if s.pwJobs == nil {
		s.pwJobs = map[string]*pwJob{}
	}
	s.pwJobs[job.ID] = job
	s.prunePWJobsLocked()
	s.pwMu.Unlock()

	log.Printf("password change job %s: %d account(s), threads=%d delay=%.1fs retries=%d proxies=%d",
		job.ID, len(targets), threads, delay, retries, len(proxies))

	go s.runPasswordJob(job, targets, proxies, opts, threads)
	writeJSON(w, http.StatusAccepted, map[string]any{"id": job.ID, "total": job.Total})
}

// runPasswordJob processes the queued accounts with a bounded worker pool.
func (s *Server) runPasswordJob(job *pwJob, targets []pwTarget, proxies []string, opts gmxpass.Options, threads int) {
	if threads < 1 {
		threads = 1
	}
	if threads > len(targets) {
		threads = len(targets)
	}
	jobs := make(chan pwTarget)
	var wg sync.WaitGroup
	for w := 0; w < threads; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range jobs {
				if s.pwJobCanceled(job) {
					continue
				}
				s.pwMu.Lock()
				job.Items[t.item].Status = pwJobItemStateRunning
				s.pwMu.Unlock()

				res := pwChangeAccount(t.email, t.oldPwd, proxies, t.prox, opts)

				// The password really changed on the provider: persist it so the
				// next fetch still works (also for "pending" rows, the old
				// password is gone either way).
				if res.PasswordChanged {
					if enc, err := s.box.Encrypt(res.New); err == nil {
						if err := s.store.SetPassword(context.Background(), t.id, enc); err != nil {
							log.Printf("password change job %s: cannot store new password for account %d: %v", job.ID, t.id, err)
						}
					} else {
						log.Printf("password change job %s: cannot encrypt new password for account %d: %v", job.ID, t.id, err)
					}
				}

				status := pwJobItemStateFailed
				if res.OK {
					status = pwJobItemStateOK
				} else if res.PasswordChanged {
					status = pwJobItemStatePending
				}

				s.pwMu.Lock()
				item := &job.Items[t.item]
				item.Status = status
				item.Message = truncateRunesStr(res.Msg, pwJobMaxMessageRunes)
				item.Detail = truncateRunesStr(res.Detail, pwJobMaxDetailRunes)
				job.Done++
				switch status {
				case pwJobItemStateOK:
					job.OK++
				case pwJobItemStatePending:
					job.Pending++
				default:
					job.Failed++
				}
				s.pwMu.Unlock()

				log.Printf("password change job %s: %s -> %s (%s)", job.ID, t.email, status, truncateRunesStr(res.Msg, 80))
			}
		}()
	}
	for _, t := range targets {
		if s.pwJobCanceled(job) {
			break
		}
		jobs <- t
	}
	close(jobs)
	wg.Wait()

	s.pwMu.Lock()
	// Accounts that were never started stay queued; mark them as failed when
	// the run was canceled so the job reaches a terminal state.
	if job.State == pwJobStateRunning {
		if job.canceled {
			job.State = pwJobStateCanceled
			for i := range job.Items {
				if job.Items[i].Status == pwJobItemStateQueued {
					job.Items[i].Status = pwJobItemStateFailed
					job.Items[i].Message = "任务已取消"
					job.Failed++
					job.Done++
				}
			}
		} else {
			job.State = pwJobStateDone
		}
		job.FinishedAt = time.Now().Unix()
	}
	okN, pendingN, failedN := job.OK, job.Pending, job.Failed
	s.pwMu.Unlock()
	log.Printf("password change job %s finished: ok=%d pending=%d failed=%d", job.ID, okN, pendingN, failedN)
}

// pwJobCanceled reports whether the job was asked to stop.
func (s *Server) pwJobCanceled(job *pwJob) bool {
	s.pwMu.Lock()
	defer s.pwMu.Unlock()
	return job.canceled
}

// GET /api/password-change — recent jobs, newest first. The password page uses
// it to restore a running job after switching tabs or reloading the browser:
// jobs run in a server goroutine, so the progress survives page navigation.
func (s *Server) handlePasswordChangeList(w http.ResponseWriter, r *http.Request) {
	s.pwMu.Lock()
	items := make([]pwJobSummary, 0, len(s.pwJobs))
	for _, j := range s.pwJobs {
		items = append(items, pwJobSummary{
			ID:         j.ID,
			State:      j.State,
			Provider:   j.Provider,
			Total:      j.Total,
			Done:       j.Done,
			OK:         j.OK,
			Pending:    j.Pending,
			Failed:     j.Failed,
			StartedAt:  j.StartedAt,
			FinishedAt: j.FinishedAt,
		})
	}
	s.pwMu.Unlock()
	sort.Slice(items, func(i, j int) bool {
		if items[i].StartedAt != items[j].StartedAt {
			return items[i].StartedAt > items[j].StartedAt
		}
		return items[i].ID > items[j].ID
	})
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// GET /api/password-change/{id}
func (s *Server) handlePasswordChangeStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.pwMu.Lock()
	job, ok := s.pwJobs[id]
	if !ok {
		s.pwMu.Unlock()
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	view := pwJobView{
		ID:         job.ID,
		State:      job.State,
		Provider:   job.Provider,
		Total:      job.Total,
		Done:       job.Done,
		OK:         job.OK,
		Pending:    job.Pending,
		Failed:     job.Failed,
		Items:      append([]pwJobItem(nil), job.Items...),
		StartedAt:  job.StartedAt,
		FinishedAt: job.FinishedAt,
	}
	s.pwMu.Unlock()
	writeJSON(w, http.StatusOK, view)
}

// POST /api/password-change/{id}/cancel
func (s *Server) handlePasswordChangeCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.pwMu.Lock()
	job, ok := s.pwJobs[id]
	if !ok {
		s.pwMu.Unlock()
		writeErr(w, http.StatusNotFound, "任务不存在")
		return
	}
	if job.State == pwJobStateRunning {
		job.canceled = true
	}
	s.pwMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// prunePWJobsLocked drops the oldest finished jobs. Caller holds s.pwMu.
func (s *Server) prunePWJobsLocked() {
	if len(s.pwJobs) <= pwJobHistory {
		return
	}
	type entry struct {
		id   string
		when int64
	}
	all := make([]entry, 0, len(s.pwJobs))
	for id, j := range s.pwJobs {
		if j.State == pwJobStateRunning {
			continue
		}
		all = append(all, entry{id: id, when: j.FinishedAt})
	}
	for len(s.pwJobs) > pwJobHistory && len(all) > 0 {
		// Drop the oldest finished job.
		oldest := 0
		for i := range all {
			if all[i].when < all[oldest].when {
				oldest = i
			}
		}
		delete(s.pwJobs, all[oldest].id)
		all = append(all[:oldest], all[oldest+1:]...)
	}
}
