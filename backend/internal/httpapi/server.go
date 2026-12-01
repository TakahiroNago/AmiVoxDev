// Package httpapi exposes the REST and SSE API of AmiVoxDev.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"amivoxdev/internal/actions"
	"amivoxdev/internal/agent"
	"amivoxdev/internal/amivoice"
	"amivoxdev/internal/config"
	"amivoxdev/internal/github"
	"amivoxdev/internal/openai"
)

// Version is reported by the health endpoint.
const Version = "0.1.0"

// Deps are the external services the API depends on.
type Deps struct {
	Transcriber Transcriber
	// PlainTranscriber recognizes without word registration. It serves
	// requests that ask for profile_words=off, which the recognition test
	// page uses to compare both settings on the same recording. Optional.
	PlainTranscriber Transcriber
	GitHub           GitHub
	LLM              LLMStatus
	Agent            ChatAgent
	Sessions         *agent.SessionStore
	Actions          *actions.Store
}

// Server wires configuration and dependencies into HTTP handlers.
type Server struct {
	cfg              config.Config
	log              *slog.Logger
	transcriber      Transcriber
	plainTranscriber Transcriber
	github           GitHub
	llm              LLMStatus
	agent            ChatAgent
	sessions         *agent.SessionStore
	actions          *actions.Store
}

// New builds the HTTP handler for the whole API.
func New(cfg config.Config, log *slog.Logger, deps Deps) http.Handler {
	s := &Server{
		cfg: cfg, log: log,
		transcriber: deps.Transcriber, plainTranscriber: deps.PlainTranscriber,
		github: deps.GitHub, llm: deps.LLM,
		agent: deps.Agent, sessions: deps.Sessions, actions: deps.Actions,
	}

	// Calls that cost money or count against third-party quotas are limited.
	// GitHub allows 30 search requests per minute for an authenticated user.
	costly := newRateLimiter(30, time.Minute)
	githubReads := newRateLimiter(30, time.Minute)
	// Writes are rare and deliberate; a low limit caps the damage of a bug.
	writes := newRateLimiter(10, time.Minute)

	small := func(h http.HandlerFunc) http.Handler { return limitBody(DefaultMaxBodyBytes, h) }
	gh := func(h http.HandlerFunc) http.Handler { return githubReads.wrap(small(h)) }

	mux := http.NewServeMux()
	mux.Handle("GET /api/health", small(s.handleHealth))
	mux.Handle("GET /api/status", small(s.handleStatus))
	mux.Handle("POST /api/transcribe",
		costly.wrap(limitBody(amivoice.MaxAudioBytes, http.HandlerFunc(s.handleTranscribe))))
	mux.Handle("POST /api/chat", costly.wrap(small(s.handleChat)))
	mux.Handle("POST /api/actions", small(s.handleProposeAction))
	mux.Handle("POST /api/actions/{id}/confirm", writes.wrap(small(s.handleConfirmAction)))
	mux.Handle("POST /api/actions/{id}/cancel", small(s.handleCancelAction))
	mux.Handle("GET /api/github/issues/search", gh(s.handleSearchIssues))
	mux.Handle("GET /api/github/repos/search", gh(s.handleSearchRepos))
	mux.Handle("GET /api/github/repos/{owner}/{repo}", gh(s.handleGetRepo))
	mux.Handle("GET /api/github/repos/{owner}/{repo}/issues/{number}", gh(s.handleGetIssue))
	mux.Handle("/api/", small(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not_found", "指定されたAPIは存在しません。")
	}))

	return chain(mux,
		recoverPanic(log),
		accessLog(log),
		securityHeaders,
		cors(cfg.AllowedOrigins),
	)
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError sends a machine-readable code and a Japanese message that is
// safe to show to the user.
func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": Version})
}

// serviceStatus describes one external service. It never includes the key.
type serviceStatus struct {
	// Configured reports whether a key or token is set.
	Configured bool `json:"configured"`
	// Connected is the result of a live check, or null when none was made.
	Connected *bool `json:"connected"`
	// Detail is a short non-secret note such as the engine, model or login.
	Detail string `json:"detail,omitempty"`
	// Error is a Japanese explanation when the live check failed.
	Error string `json:"error,omitempty"`
}

type statusResponse struct {
	AmiVoice serviceStatus `json:"amivoice"`
	OpenAI   serviceStatus `json:"openai"`
	GitHub   serviceStatus `json:"github"`
}

const statusCheckTimeout = 8 * time.Second

// handleStatus reports configuration and, where a free check exists, live
// connectivity. AmiVoice has no free check endpoint, so only its
// configuration is reported; its connectivity shows on first recognition.
func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), statusCheckTimeout)
	defer cancel()

	resp := statusResponse{
		AmiVoice: serviceStatus{Configured: s.transcriber.Configured(), Detail: s.cfg.AmiVoiceEngine},
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		resp.GitHub = s.githubStatus(ctx)
	}()
	go func() {
		defer wg.Done()
		resp.OpenAI = s.openAIStatus(ctx)
	}()
	wg.Wait()

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) openAIStatus(ctx context.Context) serviceStatus {
	st := serviceStatus{Configured: s.llm.Configured(), Detail: s.llm.Model()}
	if !st.Configured {
		return st
	}
	err := s.llm.Check(ctx)
	ok := err == nil
	st.Connected = &ok
	if !ok {
		var oe *openai.Error
		if errors.As(err, &oe) {
			st.Error = oe.UserMessage()
		} else {
			st.Error = "OpenAIの接続確認に失敗しました。"
		}
	}
	return st
}

func (s *Server) githubStatus(ctx context.Context) serviceStatus {
	if !s.github.HasToken() {
		return serviceStatus{Detail: "トークン未設定（公開情報の読み取りのみ可能）"}
	}
	st := serviceStatus{Configured: true}
	user, err := s.github.CurrentUser(ctx)
	ok := err == nil
	st.Connected = &ok
	if ok {
		st.Detail = "@" + user.Login
		return st
	}
	var ge *github.Error
	if errors.As(err, &ge) {
		st.Error = ge.UserMessage()
	} else {
		st.Error = "GitHubの接続確認に失敗しました。"
	}
	return st
}
