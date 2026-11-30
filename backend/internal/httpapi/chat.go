package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"amivoxdev/internal/agent"
	"amivoxdev/internal/openai"
)

// ChatAgent runs one user message through the tool-calling loop.
type ChatAgent interface {
	Run(ctx context.Context, sess *agent.Session, text string, emit func(agent.Event)) error
}

// LLMStatus reports the state of the language model connection.
type LLMStatus interface {
	Configured() bool
	Model() string
	Check(ctx context.Context) error
}

const chatTimeout = 3 * time.Minute

// readJSON decodes a JSON request body. Requiring the JSON content type
// means a cross-site page cannot reach these endpoints with a plain form
// post, which browsers send without a CORS preflight.
func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type は application/json を指定してください。")
		return false
	}
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large", "リクエストのサイズが大きすぎます。")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid_json", "リクエストの形式が正しくありません。")
		return false
	}
	return true
}

type chatRequest struct {
	SessionID string `json:"session_id"`
	Message   string `json:"message"`
}

// handleChat streams the agent's progress as Server-Sent Events. Each event
// is one JSON object on a "data:" line.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var req chatRequest
	if !readJSON(w, r, &req) {
		return
	}
	message := strings.TrimSpace(req.Message)
	if message == "" {
		writeError(w, http.StatusBadRequest, "empty_message", "メッセージが空です。")
		return
	}
	if utf8.RuneCountInString(message) > agent.MaxMessageRunes {
		writeError(w, http.StatusBadRequest, "message_too_long", "メッセージが長すぎます（2000文字まで）。")
		return
	}
	if !s.llm.Configured() {
		writeError(w, http.StatusServiceUnavailable, "openai_not_configured",
			(&openai.Error{Kind: openai.KindNotConfigured}).UserMessage())
		return
	}

	sess := s.sessions.Get(req.SessionID)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no") // tell nginx not to buffer the stream
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	emit := func(ev agent.Event) {
		payload, err := json.Marshal(ev)
		if err != nil {
			return
		}
		// Write errors mean the client left; the request context ends the run.
		_, _ = w.Write([]byte("data: "))
		_, _ = w.Write(payload)
		_, _ = w.Write([]byte("\n\n"))
		_ = rc.Flush()
	}

	emit(agent.Event{Type: "session", SessionID: sess.ID})

	ctx, cancel := context.WithTimeout(r.Context(), chatTimeout)
	defer cancel()

	err := s.agent.Run(ctx, sess, message, emit)
	if err != nil {
		if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
			return // the client cancelled; nobody is listening
		}
		msg, kind := chatErrorMessage(err)
		s.log.Warn("chat failed", "kind", kind)
		emit(agent.Event{Type: "error", Message: msg})
	}
	emit(agent.Event{Type: "done"})
}

func chatErrorMessage(err error) (message, kind string) {
	var oe *openai.Error
	switch {
	case errors.As(err, &oe):
		return oe.UserMessage(), "openai_" + string(oe.Kind)
	case errors.Is(err, agent.ErrBusy):
		return "前の依頼を処理中です。完了してからもう一度お試しください。", "busy"
	case errors.Is(err, agent.ErrTooManySteps):
		return "処理が複雑になりすぎたため中断しました。依頼を小さく分けてお試しください。", "too_many_steps"
	case errors.Is(err, agent.ErrInvalidMessage):
		return "メッセージが空か、長すぎます。", "invalid_message"
	case errors.Is(err, context.DeadlineExceeded):
		return "処理がタイムアウトしました。もう一度お試しください。", "timeout"
	default:
		return "AIの処理中にエラーが発生しました。もう一度お試しください。", "internal"
	}
}
