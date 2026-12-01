package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode"

	"amivoxdev/internal/amivoice"
)

var sampleAudio = []byte("\x1a\x45\xdf\xa3SECRET-AUDIO-PAYLOAD")

func transcribeRequest(body []byte, contentType string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/api/transcribe", bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return req
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) errorDetail {
	t.Helper()
	var body errorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode error body: %v (%s)", err, rec.Body.String())
	}
	return body.Error
}

func containsJapanese(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Han) {
			return true
		}
	}
	return false
}

func TestTranscribeSuccess(t *testing.T) {
	ft := &fakeTranscriber{configured: true, result: amivoice.Result{Text: "Rustのgood first issueを探して", Confidence: 0.9}}
	h, logBuf := newTestServerWith(t, testConfig(), Deps{Transcriber: ft, GitHub: &fakeGitHub{}})

	rec := do(h, transcribeRequest(sampleAudio, "audio/webm;codecs=opus"))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var body transcribeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Text != "Rustのgood first issueを探して" || body.Confidence != 0.9 {
		t.Errorf("body = %+v", body)
	}
	if body.AudioBytes != len(sampleAudio) {
		t.Errorf("AudioBytes = %d", body.AudioBytes)
	}
	if !bytes.Equal(ft.gotAudio, sampleAudio) {
		t.Error("audio was not passed through unchanged")
	}
	if ft.gotType != "audio/webm" {
		t.Errorf("content type = %q, want parameters stripped", ft.gotType)
	}
	if !ft.gotDeadline {
		t.Error("recognition must run with a deadline")
	}
	logs := logBuf.String()
	if strings.Contains(logs, "SECRET-AUDIO-PAYLOAD") {
		t.Error("audio data was logged")
	}
	if strings.Contains(logs, "good first issue") {
		t.Error("recognized text was logged")
	}
}

func TestTranscribeNotConfigured(t *testing.T) {
	ft := &fakeTranscriber{configured: false}
	h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: ft, GitHub: &fakeGitHub{}})

	rec := do(h, transcribeRequest(sampleAudio, "audio/webm"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d", rec.Code)
	}
	if e := decodeError(t, rec); e.Code != "amivoice_not_configured" {
		t.Errorf("code = %q", e.Code)
	}
	if ft.calls != 0 {
		t.Error("recognizer must not be called")
	}
}

func TestTranscribeRejectsBadInput(t *testing.T) {
	cases := []struct {
		name        string
		body        []byte
		contentType string
		status      int
		code        string
	}{
		{"missing content type", sampleAudio, "", http.StatusUnsupportedMediaType, "unsupported_audio_format"},
		{"non-audio content type", sampleAudio, "application/json", http.StatusUnsupportedMediaType, "unsupported_audio_format"},
		{"unknown audio type", sampleAudio, "audio/aac", http.StatusUnsupportedMediaType, "unsupported_audio_format"},
		{"empty body", nil, "audio/webm", http.StatusBadRequest, "empty_audio"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ft := &fakeTranscriber{configured: true}
			h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: ft, GitHub: &fakeGitHub{}})
			rec := do(h, transcribeRequest(tc.body, tc.contentType))
			if rec.Code != tc.status {
				t.Fatalf("status = %d", rec.Code)
			}
			if e := decodeError(t, rec); e.Code != tc.code {
				t.Errorf("code = %q", e.Code)
			}
			if ft.calls != 0 {
				t.Error("recognizer must not be called for invalid input")
			}
		})
	}
}

func TestTranscribeRejectsOversizedAudio(t *testing.T) {
	ft := &fakeTranscriber{configured: true}
	h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: ft, GitHub: &fakeGitHub{}})

	rec := do(h, transcribeRequest(make([]byte, amivoice.MaxAudioBytes+1), "audio/webm"))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d", rec.Code)
	}
	if ft.calls != 0 {
		t.Error("recognizer must not be called")
	}
}

func TestTranscribeErrorMapping(t *testing.T) {
	cases := []struct {
		kind   amivoice.ErrorKind
		status int
		code   string
	}{
		{amivoice.KindAuth, http.StatusBadGateway, "amivoice_auth_failed"},
		{amivoice.KindUnsupportedFormat, http.StatusUnsupportedMediaType, "unsupported_audio_format"},
		{amivoice.KindTooLarge, http.StatusRequestEntityTooLarge, "audio_too_large"},
		{amivoice.KindEmptyAudio, http.StatusBadRequest, "empty_audio"},
		{amivoice.KindNoSpeech, http.StatusUnprocessableEntity, "no_speech"},
		{amivoice.KindBusy, http.StatusServiceUnavailable, "amivoice_busy"},
		{amivoice.KindRateLimited, http.StatusTooManyRequests, "amivoice_rate_limited"},
		{amivoice.KindTimeout, http.StatusGatewayTimeout, "amivoice_timeout"},
		{amivoice.KindNetwork, http.StatusBadGateway, "amivoice_unreachable"},
		{amivoice.KindService, http.StatusBadGateway, "amivoice_service_error"},
	}
	for _, tc := range cases {
		t.Run(string(tc.kind), func(t *testing.T) {
			ft := &fakeTranscriber{configured: true, err: &amivoice.Error{Kind: tc.kind}}
			h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: ft, GitHub: &fakeGitHub{}})
			rec := do(h, transcribeRequest(sampleAudio, "audio/webm"))
			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d", rec.Code, tc.status)
			}
			e := decodeError(t, rec)
			if e.Code != tc.code {
				t.Errorf("code = %q, want %q", e.Code, tc.code)
			}
			if !containsJapanese(e.Message) {
				t.Errorf("message must be Japanese, got %q", e.Message)
			}
		})
	}
}

func TestRateLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newRateLimiter(2, time.Minute)
	l.now = func() time.Time { return now }

	h := l.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	get := func() *httptest.ResponseRecorder {
		return do(h, httptest.NewRequest(http.MethodPost, "/", nil))
	}

	if get().Code != http.StatusOK || get().Code != http.StatusOK {
		t.Fatal("first two requests must pass")
	}
	rec := get()
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third request status = %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("Retry-After header missing")
	}
	if e := decodeError(t, rec); e.Code != "rate_limited" || !containsJapanese(e.Message) {
		t.Errorf("error = %+v", e)
	}

	now = now.Add(61 * time.Second)
	if get().Code != http.StatusOK {
		t.Error("request must pass after the window resets")
	}
}

func TestTranscribeProfileWordsSwitch(t *testing.T) {
	cfg := testConfig()
	cfg.AmiVoiceProfileWords = "Tauri たうり"

	cases := []struct {
		name      string
		query     string
		wantPlain bool
	}{
		{"default uses word registration", "", false},
		{"off uses the plain recognizer", "profile_words=off", true},
		{"other values are ignored", "profile_words=Evil%20x", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			with := &fakeTranscriber{configured: true, result: amivoice.Result{Text: "Tauri"}}
			plain := &fakeTranscriber{configured: true, result: amivoice.Result{Text: "他売り"}}
			h, _ := newTestServerWith(t, cfg, Deps{Transcriber: with, PlainTranscriber: plain, GitHub: &fakeGitHub{}})

			req := transcribeRequest(sampleAudio, "audio/webm")
			req.URL.RawQuery = tc.query
			rec := do(h, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
			}
			var body transcribeResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if tc.wantPlain {
				if plain.calls != 1 || with.calls != 0 || body.ProfileWords {
					t.Errorf("plain=%d with=%d profile_words=%v", plain.calls, with.calls, body.ProfileWords)
				}
			} else if with.calls != 1 || plain.calls != 0 || !body.ProfileWords {
				t.Errorf("plain=%d with=%d profile_words=%v", plain.calls, with.calls, body.ProfileWords)
			}
		})
	}

	t.Run("off without a plain recognizer falls back", func(t *testing.T) {
		with := &fakeTranscriber{configured: true, result: amivoice.Result{Text: "Tauri"}}
		h, _ := newTestServerWith(t, cfg, Deps{Transcriber: with, GitHub: &fakeGitHub{}})
		req := transcribeRequest(sampleAudio, "audio/webm")
		req.URL.RawQuery = "profile_words=off"
		if rec := do(h, req); rec.Code != http.StatusOK || with.calls != 1 {
			t.Errorf("status = %d, calls = %d", rec.Code, with.calls)
		}
	})
}
