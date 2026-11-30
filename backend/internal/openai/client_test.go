package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"amivoxdev/internal/config"
)

const testKey = "sk-test-openai-key-XYZ789"

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "test-model", config.NewSecret(testKey), nil)
}

func asError(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("expected *Error, got %T: %v", err, err)
	}
	return e
}

func sse(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, ev := range events {
		var probe struct {
			Type string `json:"type"`
		}
		json.Unmarshal([]byte(ev), &probe)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", probe.Type, ev)
	}
}

const (
	reasoningItem = `{"id":"rs_1","type":"reasoning","encrypted_content":"ENC","summary":[]}`
	callItem      = `{"id":"fc_1","type":"function_call","call_id":"call_1","name":"search_github_issues","arguments":"{\"repo\":\"tauri-apps/tauri\"}"}`
	messageItem   = `{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"output_text","text":"こんにちは、世界"}]}`
)

func TestRespondStreamsTextAndSendsStatelessRequest(t *testing.T) {
	var gotBody map[string]any
	var gotAuth, gotPath string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		json.NewDecoder(r.Body).Decode(&gotBody)
		sse(w,
			`{"type":"response.created"}`,
			`{"type":"response.output_text.delta","delta":"こんにちは"}`,
			`{"type":"response.output_text.delta","delta":"、世界"}`,
			`{"type":"response.output_item.done","item":`+messageItem+`}`,
			`{"type":"response.completed","response":{"output":[`+messageItem+`],"usage":{"input_tokens":12,"output_tokens":5}}}`,
		)
	})

	var deltas []string
	res, err := c.Respond(context.Background(), Request{
		Instructions: "system rules",
		Input:        []json.RawMessage{UserMessage("やあ")},
		Tools:        []Tool{FunctionTool("t", "d", `{"type":"object","properties":{},"required":[],"additionalProperties":false}`)},
	}, func(d string) { deltas = append(deltas, d) })
	if err != nil {
		t.Fatalf("Respond: %v", err)
	}

	if strings.Join(deltas, "|") != "こんにちは|、世界" {
		t.Errorf("deltas = %v", deltas)
	}
	if res.Text != "こんにちは、世界" || len(res.Calls) != 0 || len(res.Output) != 1 {
		t.Errorf("result = %+v", res)
	}
	if res.Usage.InputTokens != 12 || res.Usage.OutputTokens != 5 {
		t.Errorf("usage = %+v", res.Usage)
	}

	if gotPath != "/responses" || gotAuth != "Bearer "+testKey {
		t.Errorf("path = %q, auth set = %v", gotPath, gotAuth != "")
	}
	if gotBody["model"] != "test-model" || gotBody["stream"] != true || gotBody["instructions"] != "system rules" {
		t.Errorf("body = %v", gotBody)
	}
	if gotBody["store"] != false {
		t.Error("requests must be stateless (store=false)")
	}
	if inc, _ := gotBody["include"].([]any); len(inc) != 1 || inc[0] != "reasoning.encrypted_content" {
		t.Errorf("include = %v", gotBody["include"])
	}
	tools, _ := gotBody["tools"].([]any)
	tool, _ := tools[0].(map[string]any)
	if tool["type"] != "function" || tool["name"] != "t" || tool["strict"] != true {
		t.Errorf("tool = %v", tool)
	}
}

func TestRespondReturnsFunctionCallsAndVerbatimOutput(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"type":"response.output_item.done","item":`+reasoningItem+`}`,
			`{"type":"response.function_call_arguments.delta","delta":"{\"repo\""}`,
			`{"type":"response.output_item.done","item":`+callItem+`}`,
			`{"type":"response.completed","response":{"output":[`+reasoningItem+`,`+callItem+`]}}`,
		)
	})

	res, err := c.Respond(context.Background(), Request{Input: []json.RawMessage{UserMessage("x")}}, nil)
	if err != nil {
		t.Fatalf("Respond: %v", err)
	}
	if len(res.Calls) != 1 {
		t.Fatalf("calls = %+v", res.Calls)
	}
	call := res.Calls[0]
	if call.CallID != "call_1" || call.Name != "search_github_issues" || call.Arguments != `{"repo":"tauri-apps/tauri"}` {
		t.Errorf("call = %+v", call)
	}
	// Reasoning items are kept so they can be passed back on the next turn.
	if len(res.Output) != 2 || !strings.Contains(string(res.Output[0]), `"encrypted_content":"ENC"`) {
		t.Errorf("output = %s", res.Output)
	}
}

func TestRespondFallsBackToStreamedItems(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		sse(w,
			`{"type":"response.output_item.done","item":`+callItem+`}`,
			`{"type":"response.completed","response":{}}`,
		)
	})
	res, err := c.Respond(context.Background(), Request{}, nil)
	if err != nil || len(res.Calls) != 1 {
		t.Errorf("res = %+v, err = %v", res, err)
	}
}

func TestRespondHTTPErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
		kind   ErrorKind
	}{
		{"invalid key", 401, `{"error":{"message":"Incorrect API key provided: sk-...789","type":"invalid_request_error","code":"invalid_api_key"}}`, KindAuth},
		{"rate limit", 429, `{"error":{"message":"Rate limit reached","type":"rate_limit_error","code":"rate_limit_exceeded"}}`, KindRateLimited},
		{"insufficient quota", 429, `{"error":{"type":"insufficient_quota","code":"insufficient_quota"}}`, KindQuota},
		{"credit exhausted", 429, `{"error":{"code":"credit_balance_exhausted"}}`, KindQuota},
		{"spend limit", 429, `{"error":{"code":"project_spend_limit_exceeded"}}`, KindQuota},
		{"model not found", 404, `{"error":{"code":"model_not_found"}}`, KindModelNotFound},
		{"bad request", 400, `{"error":{"code":"invalid_function_parameters"}}`, KindBadRequest},
		{"overloaded", 503, `{"error":{"code":"server_is_overloaded"}}`, KindService},
		{"non-json body", 500, `<html>oops</html>`, KindService},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			_, err := c.Respond(context.Background(), Request{}, nil)
			e := asError(t, err)
			if e.Kind != tc.kind || e.HTTPStatus != tc.status {
				t.Errorf("got %+v, want %q", e, tc.kind)
			}
			if strings.Contains(err.Error(), "sk-") || strings.Contains(e.UserMessage(), "sk-") {
				t.Errorf("error exposes upstream message: %q", err.Error())
			}
			if e.UserMessage() == "" {
				t.Error("UserMessage is empty")
			}
		})
	}
}

func TestRespondStreamErrors(t *testing.T) {
	cases := []struct {
		name  string
		event string
		kind  ErrorKind
	}{
		{"incomplete", `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}`, KindIncomplete},
		{"failed", `{"type":"response.failed","response":{"error":{"code":"server_error"}}}`, KindService},
		{"failed with rate limit", `{"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded"}}}`, KindRateLimited},
		{"error event", `{"type":"error","code":"insufficient_quota","message":"You exceeded your quota"}`, KindQuota},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				sse(w, `{"type":"response.output_text.delta","delta":"partial"}`, tc.event)
			})
			_, err := c.Respond(context.Background(), Request{}, nil)
			if e := asError(t, err); e.Kind != tc.kind {
				t.Errorf("Kind = %q, want %q", e.Kind, tc.kind)
			}
		})
	}
}

func TestRespondTruncatedStreamIsAnError(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"type":"response.output_text.delta","delta":"partial"}`)
	})
	_, err := c.Respond(context.Background(), Request{}, nil)
	if e := asError(t, err); e.Kind != KindNetwork {
		t.Errorf("Kind = %q", e.Kind)
	}
}

func TestRespondTimeoutAndCancel(t *testing.T) {
	release := make(chan struct{})
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	_, err := c.Respond(ctx, Request{}, nil)
	if e := asError(t, err); e.Kind != KindTimeout {
		t.Errorf("Kind = %q", e.Kind)
	}

	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() {
		time.Sleep(60 * time.Millisecond)
		cancel2()
	}()
	_, err = c.Respond(ctx2, Request{}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestNotConfigured(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true }))
	defer srv.Close()
	c := NewClient(srv.URL, "m", config.NewSecret(""), nil)

	if _, err := c.Respond(context.Background(), Request{}, nil); asError(t, err).Kind != KindNotConfigured {
		t.Error("Respond must fail with KindNotConfigured")
	}
	if err := c.Check(context.Background()); asError(t, err).Kind != KindNotConfigured {
		t.Error("Check must fail with KindNotConfigured")
	}
	if called {
		t.Error("API must not be called without a key")
	}
}

func TestCheck(t *testing.T) {
	var path string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		io.WriteString(w, `{"id":"test-model"}`)
	})
	if err := c.Check(context.Background()); err != nil {
		t.Fatalf("Check: %v", err)
	}
	if path != "/models/test-model" {
		t.Errorf("path = %q", path)
	}

	missing := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"error":{"code":"model_not_found"}}`)
	})
	if e := asError(t, missing.Check(context.Background())); e.Kind != KindModelNotFound {
		t.Errorf("Kind = %q", e.Kind)
	}
}

func TestReadSSEHandlesMultilineDataAndDone(t *testing.T) {
	stream := ": comment\r\nevent: a\r\ndata: {\"n\":\r\ndata: 1}\r\n\r\ndata: [DONE]\n\ndata: {\"n\":2}"
	var got []string
	err := readSSE(strings.NewReader(stream), func(data []byte) error {
		got = append(got, string(data))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "{\"n\":\n1}" || got[1] != `{"n":2}` {
		t.Errorf("got %q", got)
	}
}

func TestInputItemBuilders(t *testing.T) {
	var m map[string]string
	json.Unmarshal(UserMessage("こんにちは"), &m)
	if m["role"] != "user" || m["content"] != "こんにちは" {
		t.Errorf("user message = %v", m)
	}
	m = nil
	json.Unmarshal(FunctionOutput("call_9", `{"ok":true}`), &m)
	if m["type"] != "function_call_output" || m["call_id"] != "call_9" || m["output"] != `{"ok":true}` {
		t.Errorf("function output = %v", m)
	}
}
