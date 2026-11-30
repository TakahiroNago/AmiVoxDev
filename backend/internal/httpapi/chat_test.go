package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"amivoxdev/internal/actions"
	"amivoxdev/internal/agent"
	"amivoxdev/internal/github"
	"amivoxdev/internal/openai"
)

type fakeLLM struct {
	configured bool
	checkErr   error
	checks     int
}

func (f *fakeLLM) Configured() bool { return f.configured }
func (f *fakeLLM) Model() string    { return "test-model" }
func (f *fakeLLM) Check(ctx context.Context) error {
	f.checks++
	return f.checkErr
}

// fakeAgent emits prepared events instead of calling a model.
type fakeAgent struct {
	events []agent.Event
	err    error

	gotText    string
	gotSession string
	runs       int
}

func (f *fakeAgent) Run(ctx context.Context, sess *agent.Session, text string, emit func(agent.Event)) error {
	f.runs++
	f.gotText, f.gotSession = text, sess.ID
	for _, e := range f.events {
		emit(e)
	}
	return f.err
}

func postJSON(h http.Handler, target, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return do(h, req)
}

func parseSSE(t *testing.T, body string) []agent.Event {
	t.Helper()
	var events []agent.Event
	sc := bufio.NewScanner(strings.NewReader(body))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			if line != "" {
				t.Errorf("unexpected SSE line: %q", line)
			}
			continue
		}
		var ev agent.Event
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
			t.Fatalf("bad event JSON: %v", err)
		}
		events = append(events, ev)
	}
	return events
}

func TestChatStreamsEvents(t *testing.T) {
	ok := true
	fa := &fakeAgent{events: []agent.Event{
		{Type: "tool_start", Tool: "search_github_issues", Label: "Issue検索"},
		{Type: "tool_result", Tool: "search_github_issues", Label: "Issue検索: q（1件）", OK: &ok,
			Issues: []github.Issue{{Repo: "tauri-apps/tauri", Number: 7, Title: "Crash"}}},
		{Type: "text_delta", Delta: "1件"},
		{Type: "text_delta", Delta: "見つかりました。"},
	}}
	h, logBuf := newTestServerWith(t, testConfig(), Deps{LLM: &fakeLLM{configured: true}, Agent: fa})

	rec := postJSON(h, "/api/chat", `{"session_id":"","message":"  Tauriのissueを探して  "}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Errorf("Content-Type = %q", ct)
	}
	if rec.Header().Get("X-Accel-Buffering") != "no" {
		t.Error("proxy buffering must be disabled for the stream")
	}
	if !rec.Flushed {
		t.Error("events were not flushed")
	}

	events := parseSSE(t, rec.Body.String())
	types := make([]string, len(events))
	for i, e := range events {
		types[i] = e.Type
	}
	if strings.Join(types, ",") != "session,tool_start,tool_result,text_delta,text_delta,done" {
		t.Errorf("event types = %v", types)
	}
	if len(events[0].SessionID) != 32 || events[0].SessionID != fa.gotSession {
		t.Errorf("session event = %+v", events[0])
	}
	if events[2].Issues[0].Number != 7 {
		t.Errorf("issues = %+v", events[2].Issues)
	}
	if fa.gotText != "Tauriのissueを探して" {
		t.Errorf("message = %q, want trimmed", fa.gotText)
	}
	if strings.Contains(logBuf.String(), "Tauriのissue") {
		t.Error("the user's message was logged")
	}
}

func TestChatReusesSession(t *testing.T) {
	fa := &fakeAgent{}
	h, _ := newTestServerWith(t, testConfig(), Deps{LLM: &fakeLLM{configured: true}, Agent: fa})

	first := parseSSE(t, postJSON(h, "/api/chat", `{"message":"a"}`).Body.String())[0].SessionID
	second := parseSSE(t, postJSON(h, "/api/chat", `{"session_id":"`+first+`","message":"b"}`).Body.String())[0].SessionID
	if first != second {
		t.Errorf("session changed: %q → %q", first, second)
	}
	other := parseSSE(t, postJSON(h, "/api/chat", `{"session_id":"unknown","message":"c"}`).Body.String())[0].SessionID
	if other == first {
		t.Error("an unknown session ID must start a new session")
	}
}

func TestChatReportsAgentErrorsInJapanese(t *testing.T) {
	cases := map[string]error{
		"openai auth":  &openai.Error{Kind: openai.KindAuth},
		"openai quota": &openai.Error{Kind: openai.KindQuota},
		"busy":         agent.ErrBusy,
		"too many":     agent.ErrTooManySteps,
		"timeout":      context.DeadlineExceeded,
		"unknown":      errors.New("boom with internal detail"),
	}
	for name, runErr := range cases {
		t.Run(name, func(t *testing.T) {
			fa := &fakeAgent{events: []agent.Event{{Type: "text_delta", Delta: "途中まで"}}, err: runErr}
			h, _ := newTestServerWith(t, testConfig(), Deps{LLM: &fakeLLM{configured: true}, Agent: fa})
			events := parseSSE(t, postJSON(h, "/api/chat", `{"message":"x"}`).Body.String())
			if len(events) != 4 || events[2].Type != "error" || events[3].Type != "done" {
				t.Fatalf("events = %+v", events)
			}
			if !containsJapanese(events[2].Message) || strings.Contains(events[2].Message, "internal detail") {
				t.Errorf("message = %q", events[2].Message)
			}
		})
	}
}

func TestChatRejectsBadRequests(t *testing.T) {
	fa := &fakeAgent{}
	h, _ := newTestServerWith(t, testConfig(), Deps{LLM: &fakeLLM{configured: true}, Agent: fa})

	cases := []struct {
		name, contentType, body string
		status                  int
		code                    string
	}{
		{"form post", "application/x-www-form-urlencoded", "message=hi", 415, "unsupported_media_type"},
		{"text/plain", "text/plain", `{"message":"hi"}`, 415, "unsupported_media_type"},
		{"bad json", "application/json", `{"message":`, 400, "invalid_json"},
		{"unknown field", "application/json", `{"message":"hi","system":"override"}`, 400, "invalid_json"},
		{"empty", "application/json", `{"message":"   "}`, 400, "empty_message"},
		{"too long", "application/json", `{"message":"` + strings.Repeat("あ", agent.MaxMessageRunes+1) + `"}`, 400, "message_too_long"},
		{"too large", "application/json", `{"message":"` + strings.Repeat("a", DefaultMaxBodyBytes) + `"}`, 413, "payload_too_large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/chat", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", tc.contentType)
			rec := do(h, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d", rec.Code)
			}
			if e := decodeError(t, rec); e.Code != tc.code {
				t.Errorf("code = %q", e.Code)
			}
		})
	}
	if fa.runs != 0 {
		t.Errorf("agent ran %d times for invalid requests", fa.runs)
	}
}

func TestChatWithoutOpenAIKey(t *testing.T) {
	fa := &fakeAgent{}
	h, _ := newTestServerWith(t, testConfig(), Deps{LLM: &fakeLLM{configured: false}, Agent: fa})
	rec := postJSON(h, "/api/chat", `{"message":"hi"}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
	if e := decodeError(t, rec); e.Code != "openai_not_configured" || !containsJapanese(e.Message) {
		t.Errorf("error = %+v", e)
	}
	if fa.runs != 0 {
		t.Error("agent must not run")
	}
}

func TestStatusChecksOpenAI(t *testing.T) {
	t.Run("connected", func(t *testing.T) {
		llm := &fakeLLM{configured: true}
		h, _ := newTestServerWith(t, testConfig(), Deps{LLM: llm})
		var body statusResponse
		json.Unmarshal(get(h, "/api/status").Body.Bytes(), &body)
		if !body.OpenAI.Configured || body.OpenAI.Connected == nil || !*body.OpenAI.Connected || body.OpenAI.Detail != "test-model" {
			t.Errorf("openai = %+v", body.OpenAI)
		}
	})
	t.Run("model missing", func(t *testing.T) {
		llm := &fakeLLM{configured: true, checkErr: &openai.Error{Kind: openai.KindModelNotFound}}
		h, _ := newTestServerWith(t, testConfig(), Deps{LLM: llm})
		var body statusResponse
		json.Unmarshal(get(h, "/api/status").Body.Bytes(), &body)
		if body.OpenAI.Connected == nil || *body.OpenAI.Connected || !strings.Contains(body.OpenAI.Error, "OPENAI_MODEL") {
			t.Errorf("openai = %+v", body.OpenAI)
		}
	})
	t.Run("not configured", func(t *testing.T) {
		llm := &fakeLLM{}
		h, _ := newTestServerWith(t, testConfig(), Deps{LLM: llm})
		var body statusResponse
		json.Unmarshal(get(h, "/api/status").Body.Bytes(), &body)
		if body.OpenAI.Configured || body.OpenAI.Connected != nil || llm.checks != 0 {
			t.Errorf("openai = %+v, checks = %d", body.OpenAI, llm.checks)
		}
	})
}

// --- pending actions -------------------------------------------------------

func proposeIssue(t *testing.T, store *actions.Store) actions.Action {
	t.Helper()
	a, err := store.Propose(actions.Draft{Kind: actions.KindCreateIssue, Repo: "me/notes", Title: "調査メモ", Body: "本文"})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestConfirmExecutesIssueCreationOnce(t *testing.T) {
	store := actions.NewStore()
	gh := &fakeGitHub{hasToken: true, created: github.Created{Repo: "me/notes", Number: 12, URL: "https://github.com/me/notes/issues/12"}}
	h, logBuf := newTestServerWith(t, testConfig(), Deps{GitHub: gh, Actions: store})
	a := proposeIssue(t, store)

	rec := postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var res confirmResponse
	json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Kind != actions.KindCreateIssue || res.Number != 12 || res.URL == "" {
		t.Errorf("response = %+v", res)
	}
	if gh.gotRepo != "me/notes" || gh.gotTitle != "調査メモ" || gh.gotBody != "本文" {
		t.Errorf("GitHub got repo=%q title=%q body=%q", gh.gotRepo, gh.gotTitle, gh.gotBody)
	}

	// A second confirmation of the same action does nothing.
	again := postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":true}`)
	if again.Code != http.StatusNotFound {
		t.Errorf("second confirm status = %d", again.Code)
	}
	writes := 0
	for _, c := range gh.calls {
		if c == "create_issue" {
			writes++
		}
	}
	if writes != 1 {
		t.Errorf("issue created %d times", writes)
	}
	if !strings.Contains(logBuf.String(), "github write executed") || strings.Contains(logBuf.String(), "本文") {
		t.Errorf("audit log wrong: %s", logBuf.String())
	}
}

func TestConfirmPostsCommentWithUserEdits(t *testing.T) {
	store := actions.NewStore()
	gh := &fakeGitHub{hasToken: true, created: github.Created{Repo: "tauri-apps/tauri", Number: 42, URL: "https://github.com/x#issuecomment-1"}}
	h, _ := newTestServerWith(t, testConfig(), Deps{GitHub: gh, Actions: store})
	a, _ := store.Propose(actions.Draft{Kind: actions.KindCreateComment, Repo: "tauri-apps/tauri", Number: 42, Body: "draft"})

	rec := postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":true,"body":"edited by the user","title":"ignored for comments"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if gh.gotRepo != "tauri-apps/tauri" || gh.gotNumber != 42 || gh.gotBody != "edited by the user" {
		t.Errorf("GitHub got repo=%q number=%d body=%q", gh.gotRepo, gh.gotNumber, gh.gotBody)
	}
}

func TestConfirmRequiresExplicitApproval(t *testing.T) {
	store := actions.NewStore()
	gh := &fakeGitHub{hasToken: true}
	h, _ := newTestServerWith(t, testConfig(), Deps{GitHub: gh, Actions: store})
	a := proposeIssue(t, store)
	target := "/api/actions/" + a.ID + "/confirm"

	attempts := []struct {
		name, contentType, body string
		status                  int
	}{
		{"confirm false", "application/json", `{"confirm":false}`, 400},
		{"confirm missing", "application/json", `{}`, 400},
		{"no body", "application/json", ``, 400},
		{"form post", "application/x-www-form-urlencoded", `confirm=true`, 415},
		{"no content type", "", `{"confirm":true}`, 415},
		{"target override attempt", "application/json", `{"confirm":true,"repo":"victim/repo"}`, 400},
	}
	for _, at := range attempts {
		t.Run(at.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(at.body))
			if at.contentType != "" {
				req.Header.Set("Content-Type", at.contentType)
			}
			if rec := do(h, req); rec.Code != at.status {
				t.Errorf("status = %d, want %d", rec.Code, at.status)
			}
		})
	}

	t.Run("cross-origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"confirm":true}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://evil.example")
		if rec := do(h, req); rec.Code != http.StatusForbidden {
			t.Errorf("status = %d", rec.Code)
		}
	})

	t.Run("GET", func(t *testing.T) {
		if rec := get(h, target); rec.Code < 400 {
			t.Errorf("status = %d", rec.Code)
		}
	})

	if gh.wrote() {
		t.Fatalf("GitHub was written without approval: %v", gh.calls)
	}
	if store.Len() != 1 {
		t.Error("the action must still be pending after refused attempts")
	}
}

func TestApprovalIDIsNotLogged(t *testing.T) {
	store := actions.NewStore()
	gh := &fakeGitHub{hasToken: true, created: github.Created{Repo: "me/notes", Number: 1}}
	h, logBuf := newTestServerWith(t, testConfig(), Deps{GitHub: gh, Actions: store})
	a := proposeIssue(t, store)

	postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":false}`)
	postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":true}`)
	postJSON(h, "/api/actions/"+a.ID+"/cancel", `{}`)

	if strings.Contains(logBuf.String(), a.ID) {
		t.Errorf("approval ID appears in the log: %s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), `"path":"/api/actions/{id}/confirm"`) {
		t.Errorf("route pattern missing from the log: %s", logBuf.String())
	}
}

func TestConfirmUnknownAction(t *testing.T) {
	gh := &fakeGitHub{hasToken: true}
	h, _ := newTestServerWith(t, testConfig(), Deps{GitHub: gh})
	rec := postJSON(h, "/api/actions/does-not-exist/confirm", `{"confirm":true}`)
	if rec.Code != http.StatusNotFound || gh.wrote() {
		t.Errorf("status = %d, wrote = %v", rec.Code, gh.wrote())
	}
}

func TestConfirmRejectsInvalidEditAndKeepsAction(t *testing.T) {
	store := actions.NewStore()
	gh := &fakeGitHub{hasToken: true}
	h, _ := newTestServerWith(t, testConfig(), Deps{GitHub: gh, Actions: store})
	a := proposeIssue(t, store)

	rec := postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":true,"title":"   "}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", rec.Code)
	}
	if gh.wrote() || store.Len() != 1 {
		t.Errorf("wrote = %v, pending = %d", gh.wrote(), store.Len())
	}
}

func TestConfirmFailureHandling(t *testing.T) {
	t.Run("definite failure keeps the action for retry", func(t *testing.T) {
		store := actions.NewStore()
		gh := &fakeGitHub{hasToken: true, err: &github.Error{Kind: github.KindForbidden, HTTPStatus: 403}}
		h, _ := newTestServerWith(t, testConfig(), Deps{GitHub: gh, Actions: store})
		a := proposeIssue(t, store)

		rec := postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":true}`)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d", rec.Code)
		}
		if e := decodeError(t, rec); e.Code != "github_forbidden" || !strings.Contains(e.Message, "権限") {
			t.Errorf("error = %+v", e)
		}
		if store.Len() != 1 {
			t.Error("the action should be kept so the user can retry")
		}

		gh.err = nil
		gh.created = github.Created{Repo: "me/notes", Number: 1, URL: "https://github.com/me/notes/issues/1"}
		if rec := postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":true}`); rec.Code != http.StatusOK {
			t.Errorf("retry status = %d", rec.Code)
		}
	})

	t.Run("unknown outcome is not retried automatically", func(t *testing.T) {
		store := actions.NewStore()
		gh := &fakeGitHub{hasToken: true, err: &github.Error{Kind: github.KindTimeout}}
		h, _ := newTestServerWith(t, testConfig(), Deps{GitHub: gh, Actions: store})
		a := proposeIssue(t, store)

		rec := postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":true}`)
		if e := decodeError(t, rec); e.Code != "github_write_unknown" || !strings.Contains(e.Message, "GitHub上で確認") {
			t.Errorf("error = %+v", e)
		}
		if store.Len() != 0 {
			t.Error("the action must be dropped to avoid a duplicate write")
		}
	})
}

func TestCancelAction(t *testing.T) {
	store := actions.NewStore()
	gh := &fakeGitHub{hasToken: true}
	h, _ := newTestServerWith(t, testConfig(), Deps{GitHub: gh, Actions: store})
	a := proposeIssue(t, store)

	if rec := postJSON(h, "/api/actions/"+a.ID+"/cancel", `{}`); rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d", rec.Code)
	}
	if store.Len() != 0 {
		t.Error("action still pending")
	}
	if rec := postJSON(h, "/api/actions/"+a.ID+"/confirm", `{"confirm":true}`); rec.Code != http.StatusNotFound {
		t.Errorf("confirm after cancel: status = %d", rec.Code)
	}
	if rec := postJSON(h, "/api/actions/"+a.ID+"/cancel", `{}`); rec.Code != http.StatusNoContent {
		t.Errorf("cancelling twice: status = %d", rec.Code)
	}
	if gh.wrote() {
		t.Error("a cancelled action was executed")
	}
}

func TestProposeActionFromUI(t *testing.T) {
	store := actions.NewStore()
	gh := &fakeGitHub{hasToken: true}
	h, _ := newTestServerWith(t, testConfig(), Deps{GitHub: gh, Actions: store})

	rec := postJSON(h, "/api/actions", `{"kind":"create_comment","repo":"tauri-apps/tauri","number":42,"body":"LGTM"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var a actions.Action
	json.Unmarshal(rec.Body.Bytes(), &a)
	if len(a.ID) != 32 || a.Kind != actions.KindCreateComment || a.Number != 42 {
		t.Errorf("action = %+v", a)
	}
	if gh.wrote() {
		t.Fatal("proposing must not write to GitHub")
	}

	bad := []string{
		`{"kind":"delete_repository","repo":"o/r","body":"x"}`,
		`{"kind":"create_comment","repo":"o/r","number":0,"body":"x"}`,
		`{"kind":"create_issue","repo":"bad","title":"t","body":"x"}`,
		`{"kind":"create_issue","repo":"o/r","title":"t","body":"x","id":"chosen-by-caller"}`,
	}
	for _, body := range bad {
		if rec := postJSON(h, "/api/actions", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d", body, rec.Code)
		}
	}
	if store.Len() != 1 {
		t.Errorf("pending = %d", store.Len())
	}
}
