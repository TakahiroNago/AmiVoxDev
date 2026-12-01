package httpapi

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"amivoxdev/internal/amivoice"
)

// Transcriber turns audio held in memory into text.
type Transcriber interface {
	Configured() bool
	Recognize(ctx context.Context, audio []byte, contentType string) (amivoice.Result, error)
}

const transcribeTimeout = 75 * time.Second

// allowedAudioTypes are the header-bearing containers that AmiVoice accepts
// without an explicit format name.
var allowedAudioTypes = map[string]bool{
	"audio/webm":  true,
	"audio/ogg":   true,
	"audio/wav":   true,
	"audio/x-wav": true,
	"audio/wave":  true,
	"audio/mpeg":  true,
	"audio/mp3":   true,
	"audio/flac":  true,
}

type transcribeResponse struct {
	Text       string  `json:"text"`
	Confidence float64 `json:"confidence"`
	// ElapsedMs is the measured time spent waiting for AmiVoice.
	ElapsedMs int64 `json:"elapsed_ms"`
	// AudioBytes is the size of the audio that was recognized.
	AudioBytes int `json:"audio_bytes"`
	// ProfileWords reports whether word registration was applied.
	ProfileWords bool `json:"profile_words"`
}

// handleTranscribe accepts raw audio in the request body and returns the
// recognized text. The audio lives only in memory for the duration of the
// request and is never logged or stored.
func (s *Server) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	if !s.transcriber.Configured() {
		writeError(w, http.StatusServiceUnavailable, "amivoice_not_configured",
			"AmiVoice APIキーが設定されていません。.env の AMIVOICE_API_KEY を設定してください。")
		return
	}

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !allowedAudioTypes[mediaType] {
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_audio_format",
			"対応していない音声形式です。WebM、Ogg、WAV、MP3、FLAC のいずれかで送信してください。")
		return
	}

	audio, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeTranscribeError(w, &amivoice.Error{Kind: amivoice.KindTooLarge})
			return
		}
		writeError(w, http.StatusBadRequest, "invalid_request", "音声データを受信できませんでした。もう一度お試しください。")
		return
	}
	if len(audio) == 0 {
		writeTranscribeError(w, &amivoice.Error{Kind: amivoice.KindEmptyAudio})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), transcribeTimeout)
	defer cancel()

	// A request can only turn word registration off, never supply its own
	// words: what is sent to AmiVoice stays under the server's configuration.
	transcriber, withWords := s.transcriber, s.cfg.AmiVoiceProfileWords != ""
	if r.URL.Query().Get("profile_words") == "off" && s.plainTranscriber != nil {
		transcriber, withWords = s.plainTranscriber, false
	}

	start := time.Now()
	res, err := transcriber.Recognize(ctx, audio, mediaType)
	elapsed := time.Since(start)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return // the client went away; there is nobody to answer
		}
		var ae *amivoice.Error
		if !errors.As(err, &ae) {
			ae = &amivoice.Error{Kind: amivoice.KindService}
		}
		// Only the classification is logged, never audio or recognized text.
		s.log.Warn("transcribe failed",
			"kind", string(ae.Kind), "code", ae.Code, "upstream_status", ae.HTTPStatus,
			"audio_bytes", len(audio), "elapsed_ms", elapsed.Milliseconds())
		writeTranscribeError(w, ae)
		return
	}

	s.log.Info("transcribe ok", "audio_bytes", len(audio), "elapsed_ms", elapsed.Milliseconds(), "profile_words", withWords)
	writeJSON(w, http.StatusOK, transcribeResponse{
		Text:         res.Text,
		Confidence:   res.Confidence,
		ElapsedMs:    elapsed.Milliseconds(),
		AudioBytes:   len(audio),
		ProfileWords: withWords,
	})
}

func writeTranscribeError(w http.ResponseWriter, e *amivoice.Error) {
	switch e.Kind {
	case amivoice.KindNotConfigured:
		writeError(w, http.StatusServiceUnavailable, "amivoice_not_configured",
			"AmiVoice APIキーが設定されていません。.env の AMIVOICE_API_KEY を設定してください。")
	case amivoice.KindAuth:
		writeError(w, http.StatusBadGateway, "amivoice_auth_failed",
			"AmiVoice APIの認証に失敗しました。APIキーとエンジン名（AMIVOICE_ENGINE）の設定を確認してください。")
	case amivoice.KindUnsupportedFormat:
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_audio_format",
			"この音声形式は認識できませんでした。別のブラウザで試すか、録音し直してください。")
	case amivoice.KindTooLarge:
		writeError(w, http.StatusRequestEntityTooLarge, "audio_too_large",
			"音声データが大きすぎます（上限 約16MB）。短く区切って話してください。")
	case amivoice.KindEmptyAudio:
		writeError(w, http.StatusBadRequest, "empty_audio",
			"音声データが空です。マイクが有効か確認して、もう一度録音してください。")
	case amivoice.KindNoSpeech:
		writeError(w, http.StatusUnprocessableEntity, "no_speech",
			"音声を聞き取れませんでした。マイクに近づいて、はっきりと話してみてください。")
	case amivoice.KindBusy:
		writeError(w, http.StatusServiceUnavailable, "amivoice_busy",
			"AmiVoice APIが混み合っています。少し待ってからもう一度お試しください。")
	case amivoice.KindRateLimited:
		writeError(w, http.StatusTooManyRequests, "amivoice_rate_limited",
			"AmiVoice APIの利用制限に達しました。しばらく待ってからお試しください。")
	case amivoice.KindTimeout:
		writeError(w, http.StatusGatewayTimeout, "amivoice_timeout",
			"音声認識がタイムアウトしました。短めに話して、もう一度お試しください。")
	case amivoice.KindNetwork:
		writeError(w, http.StatusBadGateway, "amivoice_unreachable",
			"AmiVoice APIに接続できませんでした。ネットワーク接続を確認してください。")
	default:
		writeError(w, http.StatusBadGateway, "amivoice_service_error",
			"AmiVoice API側でエラーが発生しました。時間をおいてもう一度お試しください。")
	}
}
