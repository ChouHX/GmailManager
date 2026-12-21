package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"gmailmanager/internal/gmxpass"
)

// fakeChanger replaces the real GMX HTTP flow in tests.
func fakeChanger(t *testing.T, fn func(email, old string) gmxpass.Result) {
	t.Helper()
	old := pwChangeAccount
	pwChangeAccount = func(email, oldPassword string, proxies []string, proxyIdx int, opts gmxpass.Options) gmxpass.Result {
		return fn(email, oldPassword)
	}
	t.Cleanup(func() { pwChangeAccount = old })
}

func (e *testEnv) waitJob(t *testing.T, id string) pwJobView {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		code, body := e.do(t, "GET", "/api/password-change/"+id, nil)
		if code != 200 {
			t.Fatalf("job status: %d %s", code, body)
		}
		var view pwJobView
		if err := json.Unmarshal(body, &view); err != nil {
			t.Fatal(err)
		}
		if view.State != pwJobStateRunning {
			return view
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish", id)
	return pwJobView{}
}

func TestPasswordChangeJobByProvider(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	// Two GMX accounts (old passwords) + one Gmail account that must be ignored.
	for _, body := range []map[string]string{
		{"email": "a@gmx.net", "provider": "gmx", "password": "oldpass1"},
		{"email": "b@gmx.net", "provider": "gmx", "password": "oldpass2"},
		{"email": "c@gmail.com", "provider": "gmail", "appPassword": "apppass"},
	} {
		if code, resp := e.do(t, "POST", "/api/accounts", body); code != 201 {
			t.Fatalf("create account: %d %s", code, resp)
		}
	}

	fakeChanger(t, func(email, old string) gmxpass.Result {
		return gmxpass.Result{Email: email, Old: old, New: old + "!Aa9", PasswordChanged: true, OK: true, Msg: "成功"}
	})

	code, body := e.do(t, "POST", "/api/password-change", map[string]any{
		"provider": "gmx", "suffix": "!Aa9", "threads": 2, "delaySeconds": 0.01, "timeoutSeconds": 1, "retries": 0,
	})
	if code != 202 {
		t.Fatalf("start job: %d %s", code, body)
	}
	var start struct {
		ID    string `json:"id"`
		Total int    `json:"total"`
	}
	_ = json.Unmarshal(body, &start)
	if start.ID == "" || start.Total != 2 {
		t.Fatalf("unexpected start response: %s", body)
	}

	view := e.waitJob(t, start.ID)
	if view.State != pwJobStateDone || view.Total != 2 || view.OK != 2 || view.Failed != 0 {
		t.Fatalf("unexpected job view: %+v", view)
	}
	for _, it := range view.Items {
		if it.Status != pwJobItemStateOK || it.Message != "成功" {
			t.Errorf("item: %+v", it)
		}
	}

	// The stored password must be the new one, so fetching keeps working.
	code, body = e.do(t, "GET", "/api/accounts/1/secret", nil)
	if code != 200 {
		t.Fatalf("secret: %d %s", code, body)
	}
	var sec struct {
		Password string `json:"password"`
	}
	_ = json.Unmarshal(body, &sec)
	if sec.Password != "oldpass1!Aa9" {
		t.Fatalf("password not updated in db: %s", body)
	}
}

func TestPasswordChangeJobPendingStillStoresPassword(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	if code, resp := e.do(t, "POST", "/api/accounts", map[string]string{
		"email": "p@gmx.net", "provider": "gmx", "password": "oldpass1",
	}); code != 201 {
		t.Fatalf("create account: %d %s", code, resp)
	}
	fakeChanger(t, func(email, old string) gmxpass.Result {
		return gmxpass.Result{Email: email, Old: old, New: old + "!Aa9", PasswordChanged: true, OK: false,
			Msg: "改密成功但新密码回验失败", Detail: "timeout"}
	})
	code, body := e.do(t, "POST", "/api/password-change", map[string]any{"provider": "gmx", "delaySeconds": 0.01, "timeoutSeconds": 1})
	if code != 202 {
		t.Fatalf("start: %d %s", code, body)
	}
	var start struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &start)
	view := e.waitJob(t, start.ID)
	if view.Pending != 1 || view.OK != 0 || view.Failed != 0 {
		t.Fatalf("unexpected view: %+v", view)
	}
	if view.Items[0].Status != pwJobItemStatePending || view.Items[0].Detail != "timeout" {
		t.Fatalf("unexpected item: %+v", view.Items[0])
	}
	// Even a pending change means the old password no longer works: the new
	// one must be stored.
	code, body = e.do(t, "GET", "/api/accounts/1/secret", nil)
	if code != 200 || !strings.Contains(string(body), "oldpass1!Aa9") {
		t.Fatalf("pending password not stored: %s", body)
	}
}

func TestPasswordChangeValidation(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)

	// Only GMX and Mail.com are supported.
	code, body := e.do(t, "POST", "/api/password-change", map[string]any{"provider": "gmail"})
	if code != 400 || !strings.Contains(string(body), "GMX") {
		t.Fatalf("gmail provider should be rejected: %d %s", code, body)
	}
	// Need a target.
	code, body = e.do(t, "POST", "/api/password-change", map[string]any{})
	if code != 400 {
		t.Fatalf("empty target should be rejected: %d %s", code, body)
	}
	// Unknown job.
	code, _ = e.do(t, "GET", "/api/password-change/nope", nil)
	if code != 404 {
		t.Fatalf("unknown job should 404, got %d", code)
	}
	// Selection containing a non-GMX account: that row fails, the rest runs.
	if code, resp := e.do(t, "POST", "/api/accounts", map[string]string{
		"email": "x@gmail.com", "provider": "gmail", "appPassword": "apppass",
	}); code != 201 {
		t.Fatalf("create gmail: %d %s", code, resp)
	}
	if code, resp := e.do(t, "POST", "/api/accounts", map[string]string{
		"email": "y@mail.com", "provider": "mailcom", "password": "oldpass1",
	}); code != 201 {
		t.Fatalf("create mailcom: %d %s", code, resp)
	}
	fakeChanger(t, func(email, old string) gmxpass.Result {
		return gmxpass.Result{Email: email, Old: old, New: old + "!Aa9", PasswordChanged: true, OK: true, Msg: "成功"}
	})
	code, body = e.do(t, "POST", "/api/password-change", map[string]any{
		"ids": []int64{1, 2}, "delaySeconds": 0.01, "timeoutSeconds": 1,
	})
	if code != 202 {
		t.Fatalf("start by ids: %d %s", code, body)
	}
	var start struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &start)
	view := e.waitJob(t, start.ID)
	if view.Total != 2 || view.OK != 1 || view.Failed != 1 {
		t.Fatalf("unexpected view: %+v", view)
	}
	for _, it := range view.Items {
		if it.Email == "x@gmail.com" && (it.Status != pwJobItemStateFailed || !strings.Contains(it.Message, "GMX")) {
			t.Errorf("gmail row should fail with a clear message: %+v", it)
		}
	}
}

func TestPasswordChangeRequiresAuth(t *testing.T) {
	e := newTestEnv(t)
	if code, _ := e.do(t, "POST", "/api/password-change", map[string]any{"provider": "gmx"}); code != 401 {
		t.Fatalf("expected 401, got %d", code)
	}
}

func TestPasswordChangeCancel(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	for _, email := range []string{"c1@gmx.net", "c2@gmx.net", "c3@gmx.net"} {
		if code, resp := e.do(t, "POST", "/api/accounts", map[string]string{
			"email": email, "provider": "gmx", "password": "oldpass1",
		}); code != 201 {
			t.Fatalf("create account: %d %s", code, resp)
		}
	}

	release := make(chan struct{})
	started := make(chan struct{}, 1)
	fakeChanger(t, func(email, old string) gmxpass.Result {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return gmxpass.Result{Email: email, Old: old, New: old + "!Aa9", PasswordChanged: true, OK: true, Msg: "成功"}
	})

	code, body := e.do(t, "POST", "/api/password-change", map[string]any{
		"provider": "gmx", "threads": 1, "delaySeconds": 0.01, "timeoutSeconds": 1,
	})
	if code != 202 {
		t.Fatalf("start: %d %s", code, body)
	}
	var start struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &start)

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start")
	}

	if code, body := e.do(t, "POST", "/api/password-change/"+start.ID+"/cancel", nil); code != 200 {
		t.Fatalf("cancel: %d %s", code, body)
	}
	close(release)

	view := e.waitJob(t, start.ID)
	if view.State != pwJobStateCanceled {
		t.Fatalf("expected canceled state, got %+v", view)
	}
	if view.OK != 1 {
		t.Fatalf("first account should have finished: %+v", view)
	}
	for _, it := range view.Items {
		if it.Status == pwJobItemStateFailed && !strings.Contains(it.Message, "取消") {
			t.Errorf("queued rows should be marked canceled: %+v", it)
		}
	}
}

// TestPasswordChangeListRestoresJob covers the "switch tab and come back"
// requirement: the job list must expose the running job with its counts so the
// page can resume polling, even though the job runs in the server goroutine.
func TestPasswordChangeListRestoresJob(t *testing.T) {
	e := newTestEnv(t)
	e.login(t)
	if code, resp := e.do(t, "POST", "/api/accounts", map[string]string{
		"email": "l@gmx.net", "provider": "gmx", "password": "oldpass1",
	}); code != 201 {
		t.Fatalf("create account: %d %s", code, resp)
	}
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	fakeChanger(t, func(email, old string) gmxpass.Result {
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		return gmxpass.Result{Email: email, Old: old, New: old + "!Aa9", PasswordChanged: true, OK: true, Msg: "成功"}
	})

	code, body := e.do(t, "POST", "/api/password-change", map[string]any{
		"provider": "gmx", "delaySeconds": 0.01, "timeoutSeconds": 1,
	})
	if code != 202 {
		t.Fatalf("start: %d %s", code, body)
	}
	var start struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(body, &start)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not start")
	}

	// While the job is blocked in a worker, the list must show it as running.
	code, body = e.do(t, "GET", "/api/password-change", nil)
	if code != 200 {
		t.Fatalf("list jobs: %d %s", code, body)
	}
	var list struct {
		Items []pwJobSummary `json:"items"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].ID != start.ID || list.Items[0].State != pwJobStateRunning ||
		list.Items[0].Provider != "gmx" || list.Items[0].Total != 1 {
		t.Fatalf("running job not listed correctly: %s", body)
	}
	if list.Items[0].Done != 0 || list.Items[0].OK != 0 {
		t.Fatalf("unexpected counters while running: %s", body)
	}

	close(release)
	view := e.waitJob(t, start.ID)
	if view.State != pwJobStateDone || view.OK != 1 || view.Provider != "gmx" {
		t.Fatalf("unexpected final view: %+v", view)
	}

	// After completion the list still carries the finished job (newest first).
	code, body = e.do(t, "GET", "/api/password-change", nil)
	if code != 200 {
		t.Fatalf("list jobs after done: %d %s", code, body)
	}
	_ = json.Unmarshal(body, &list)
	if len(list.Items) != 1 || list.Items[0].State != pwJobStateDone || list.Items[0].OK != 1 || list.Items[0].FinishedAt == 0 {
		t.Fatalf("finished job missing from list: %s", body)
	}
}

func TestPasswordChangeListRequiresAuth(t *testing.T) {
	e := newTestEnv(t)
	if code, _ := e.do(t, "GET", "/api/password-change", nil); code != 401 {
		t.Fatalf("expected 401, got %d", code)
	}
}
