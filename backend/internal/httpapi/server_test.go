package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"amivoxdev/internal/actions"
	"amivoxdev/internal/agent"
	"amivoxdev/internal/amivoice"
	"amivoxdev/internal/config"
)

const (
	testOrigin = "http://localhost:5173"
	testSecret = "secret-key-value-98765"
)

func testConfig() config.Config {
	return config.Config{
		Port:           "8080",
		AllowedOrigins: []string{testOrigin},
		AmiVoiceAPIKey: config.NewSecret(testSecret),
		AmiVoiceEngine: "-a-general",
		OpenAIModel:    "test-model",
	}
}

// fakeTranscriber stands in for AmiVoice so tests never call the real API.
type fakeTranscriber struct {
	configured bool
	result     amivoice.Result
	err        error

	calls       int
	gotAudio    []byte
	gotType     string
	gotDeadline bool
}

func (f *fakeTranscriber) Configured() bool { return f.configured }

func (f *fakeTranscriber) Recognize(ctx context.Context, audio []byte, contentType string) (amivoice.Result, error) {
	f.calls++
	f.gotAudio = audio
	f.gotType = contentType
	_, f.gotDeadline = ctx.Deadline()
	return f.result, f.err
}

func newTestServer(t *testing.T, cfg config.Config) (http.Handler, *bytes.Buffer) {
	t.Helper()
	return newTestServerWith(t, cfg, Deps{Transcriber: &fakeTranscriber{configured: cfg.AmiVoiceAPIKey.IsSet()}, GitHub: &fakeGitHub{}})
}

// newTestServerWith builds a server from the given fakes. Dependencies left
// nil get inert fakes, so no test can reach a real external service.
func newTestServerWith(t *testing.T, cfg config.Config, deps Deps) (http.Handler, *bytes.Buffer) {
	t.Helper()
	if deps.Transcriber == nil {
		deps.Transcriber = &fakeTranscriber{}
	}
	if deps.GitHub == nil {
		deps.GitHub = &fakeGitHub{}
	}
	if deps.LLM == nil {
		deps.LLM = &fakeLLM{}
	}
	if deps.Agent == nil {
		deps.Agent = &fakeAgent{}
	}
	if deps.Sessions == nil {
		deps.Sessions = agent.NewSessionStore()
	}
	if deps.Actions == nil {
		deps.Actions = actions.NewStore()
	}
	var logBuf bytes.Buffer
	return New(cfg, slog.New(slog.NewJSONHandler(&logBuf, nil)), deps), &logBuf
}

func do(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealth(t *testing.T) {
	h, _ := newTestServer(t, testConfig())
	rec := do(h, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["status"] != "ok" {
		t.Errorf("body = %v", body)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
}

func TestStatusReportsConfigurationWithoutSecrets(t *testing.T) {
	h, logBuf := newTestServer(t, testConfig())
	rec := do(h, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !body.AmiVoice.Configured {
		t.Error("amivoice should be configured")
	}
	if body.OpenAI.Configured || body.GitHub.Configured {
		t.Error("openai and github should not be configured")
	}
	if strings.Contains(rec.Body.String(), testSecret) {
		t.Error("status response leaks the secret")
	}
	if strings.Contains(logBuf.String(), testSecret) {
		t.Error("log leaks the secret")
	}
}

func TestUnknownRouteReturnsJSON404(t *testing.T) {
	h, _ := newTestServer(t, testConfig())
	rec := do(h, httptest.NewRequest(http.MethodGet, "/api/nope", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Error.Code != "not_found" || body.Error.Message == "" {
		t.Errorf("body = %+v", body)
	}
}

func TestCORS(t *testing.T) {
	h, _ := newTestServer(t, testConfig())

	t.Run("allowed origin", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
		req.Header.Set("Origin", testOrigin)
		rec := do(h, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != testOrigin {
			t.Errorf("Access-Control-Allow-Origin = %q", got)
		}
	})

	t.Run("preflight", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodOptions, "/api/status", nil)
		req.Header.Set("Origin", testOrigin)
		req.Header.Set("Access-Control-Request-Method", "POST")
		rec := do(h, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d", rec.Code)
		}
		if !strings.Contains(rec.Header().Get("Access-Control-Allow-Methods"), "POST") {
			t.Errorf("Allow-Methods = %q", rec.Header().Get("Access-Control-Allow-Methods"))
		}
	})

	t.Run("disallowed origin is rejected", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
		req.Header.Set("Origin", "https://evil.example")
		rec := do(h, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d", rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("Access-Control-Allow-Origin = %q", got)
		}
	})

	t.Run("no origin header passes", func(t *testing.T) {
		rec := do(h, httptest.NewRequest(http.MethodGet, "/api/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
	})
}

func TestLimitBody(t *testing.T) {
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "too large")
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	h := limitBody(16, echo)

	t.Run("within limit", func(t *testing.T) {
		rec := do(h, httptest.NewRequest(http.MethodPost, "/", strings.NewReader("small")))
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d", rec.Code)
		}
	})

	t.Run("declared length over limit", func(t *testing.T) {
		rec := do(h, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat("x", 64))))
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("status = %d", rec.Code)
		}
	})

	t.Run("undeclared length over limit", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/", io.NopCloser(strings.NewReader(strings.Repeat("x", 64))))
		req.ContentLength = -1
		rec := do(h, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("status = %d", rec.Code)
		}
	})
}

func TestRecoverPanic(t *testing.T) {
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))
	h := recoverPanic(log)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("boom " + testSecret)
	}))
	rec := do(h, httptest.NewRequest(http.MethodGet, "/api/x", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(logBuf.String(), testSecret) || strings.Contains(rec.Body.String(), testSecret) {
		t.Error("panic value leaked")
	}
}

func TestAccessLogOmitsQueryAndHeaders(t *testing.T) {
	h, logBuf := newTestServer(t, testConfig())
	req := httptest.NewRequest(http.MethodGet, "/api/health?token="+testSecret, nil)
	req.Header.Set("Authorization", "Bearer "+testSecret)
	do(h, req)
	if strings.Contains(logBuf.String(), testSecret) {
		t.Errorf("access log leaks request data: %s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), `"path":"/api/health"`) {
		t.Errorf("access log missing path: %s", logBuf.String())
	}
}
