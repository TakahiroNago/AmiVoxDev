package amivoice

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"amivoxdev/internal/config"
)

const testKey = "amivoice-test-key-abc123"

var testAudio = []byte("\x1a\x45\xdf\xa3fake-webm-bytes")

func newClient(url string) *Client {
	return NewClient(url, "-a-general", config.NewSecret(testKey), nil)
}

func asError(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("expected *Error, got %T: %v", err, err)
	}
	return e
}

func TestRecognizeSuccess(t *testing.T) {
	var gotAuth, gotQuery string
	var partNames []string
	var gotEngine, gotAudioType string
	var gotAudio []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotQuery = r.URL.RawQuery
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			t.Errorf("content type: %v", err)
		}
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Errorf("NextPart: %v", err)
				break
			}
			data, _ := io.ReadAll(p)
			partNames = append(partNames, p.FormName())
			switch p.FormName() {
			case "d":
				gotEngine = string(data)
			case "a":
				gotAudio = data
				gotAudioType = p.Header.Get("Content-Type")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"results":[{"tokens":[],"confidence":0.93,"starttime":100,"endtime":1900,"tags":[],"rulename":"","text":"Tauriで good first issue を探して"}],"utteranceid":"20260101/00/abc","text":"Tauriで good first issue を探して","code":"","message":""}`)
	}))
	defer srv.Close()

	res, err := newClient(srv.URL).Recognize(context.Background(), testAudio, "audio/webm")
	if err != nil {
		t.Fatalf("Recognize: %v", err)
	}
	if res.Text != "Tauriで good first issue を探して" {
		t.Errorf("Text = %q", res.Text)
	}
	if res.Confidence != 0.93 {
		t.Errorf("Confidence = %v", res.Confidence)
	}
	if gotAuth != "Bearer "+testKey {
		t.Errorf("Authorization header not sent as Bearer token")
	}
	if gotQuery != "" {
		t.Errorf("query string must be empty, got %q", gotQuery)
	}
	if len(partNames) != 2 || partNames[0] != "d" || partNames[1] != "a" {
		t.Errorf("parts = %v; the audio part must be last and the key must not be a form field", partNames)
	}
	if gotEngine != "grammarFileNames=-a-general" {
		t.Errorf("d = %q", gotEngine)
	}
	if !bytes.Equal(gotAudio, testAudio) {
		t.Errorf("audio was altered in transit")
	}
	if gotAudioType != "audio/webm" {
		t.Errorf("audio content type = %q", gotAudioType)
	}
}

func TestRecognizeResponseCodes(t *testing.T) {
	cases := []struct {
		code      string
		message   string
		kind      ErrorKind
		retryable bool
	}{
		{"-", "received illegal service authorization", KindAuth, false},
		{"+", "received unsupported audio format", KindUnsupportedFormat, false},
		{"%", "received too large audio data from client", KindTooLarge, false},
		{">", "failed to send audio data to recognizer server", KindEmptyAudio, false},
		{"o", "recognition result is rejected because confidence is below the threshold", KindNoSpeech, false},
		{"b", "recognition result is rejected because recognizer server is busy", KindBusy, true},
		{"$", "timeout occurred while receiving audio data from client", KindTimeout, true},
		{"!", "failed to connect to recognizer server", KindService, true},
		{"<", "failed to receive recognition result from recognizer server", KindService, true},
		{"#", "received invalid recognition result from recognizer server", KindService, true},
		{"?", "recognition result is rejected because fatal error occurred in recognizer server", KindService, true},
		{"x", "recognition result is rejected because grammar files are not loaded", KindService, true},
		{"c", "recognition result is rejected because the recognition process is cancelled", KindService, true},
	}
	for _, tc := range cases {
		t.Run("code "+tc.code, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, `{"results":[{"tokens":[],"tags":[],"rulename":"","text":""}],"text":"","code":"`+tc.code+`","message":"`+tc.message+`"}`)
			}))
			defer srv.Close()

			_, err := newClient(srv.URL).Recognize(context.Background(), testAudio, "audio/webm")
			e := asError(t, err)
			if e.Kind != tc.kind {
				t.Errorf("Kind = %q, want %q", e.Kind, tc.kind)
			}
			if e.Code != tc.code {
				t.Errorf("Code = %q", e.Code)
			}
			if e.Retryable() != tc.retryable {
				t.Errorf("Retryable = %v, want %v", e.Retryable(), tc.retryable)
			}
		})
	}
}

func TestRecognizeEmptyTextIsNoSpeech(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"results":[{"text":""}],"text":"  ","code":"","message":""}`)
	}))
	defer srv.Close()

	_, err := newClient(srv.URL).Recognize(context.Background(), testAudio, "audio/webm")
	if e := asError(t, err); e.Kind != KindNoSpeech {
		t.Errorf("Kind = %q", e.Kind)
	}
}

func TestRecognizeHTTPStatuses(t *testing.T) {
	cases := map[int]ErrorKind{
		http.StatusUnauthorized:          KindAuth,
		http.StatusForbidden:             KindAuth,
		http.StatusRequestEntityTooLarge: KindTooLarge,
		http.StatusTooManyRequests:       KindRateLimited,
		http.StatusGatewayTimeout:        KindTimeout,
		http.StatusInternalServerError:   KindService,
		http.StatusServiceUnavailable:    KindService,
	}
	for status, kind := range cases {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
			}))
			defer srv.Close()

			_, err := newClient(srv.URL).Recognize(context.Background(), testAudio, "audio/webm")
			e := asError(t, err)
			if e.Kind != kind || e.HTTPStatus != status {
				t.Errorf("got %+v, want kind %q", e, kind)
			}
		})
	}
}

func TestRecognizeInvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<html>gateway error</html>`)
	}))
	defer srv.Close()

	_, err := newClient(srv.URL).Recognize(context.Background(), testAudio, "audio/webm")
	if e := asError(t, err); e.Kind != KindService {
		t.Errorf("Kind = %q", e.Kind)
	}
}

func TestRecognizeLocalValidation(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	t.Run("not configured", func(t *testing.T) {
		c := NewClient(srv.URL, "-a-general", config.NewSecret(""), nil)
		_, err := c.Recognize(context.Background(), testAudio, "audio/webm")
		if e := asError(t, err); e.Kind != KindNotConfigured {
			t.Errorf("Kind = %q", e.Kind)
		}
	})
	t.Run("empty audio", func(t *testing.T) {
		_, err := newClient(srv.URL).Recognize(context.Background(), nil, "audio/webm")
		if e := asError(t, err); e.Kind != KindEmptyAudio {
			t.Errorf("Kind = %q", e.Kind)
		}
	})
	t.Run("too large", func(t *testing.T) {
		_, err := newClient(srv.URL).Recognize(context.Background(), make([]byte, MaxAudioBytes+1), "audio/webm")
		if e := asError(t, err); e.Kind != KindTooLarge {
			t.Errorf("Kind = %q", e.Kind)
		}
	})
	if called {
		t.Error("the API must not be called when local validation fails")
	}
}

func TestRecognizeTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := newClient(srv.URL).Recognize(ctx, testAudio, "audio/webm")
	if e := asError(t, err); e.Kind != KindTimeout {
		t.Errorf("Kind = %q", e.Kind)
	}
}

func TestRecognizeCancelled(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err := newClient(srv.URL).Recognize(ctx, testAudio, "audio/webm")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestRecognizeNetworkErrorDoesNotLeakKeyOrURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // connection refused from here on

	_, err := newClient(url).Recognize(context.Background(), testAudio, "audio/webm")
	e := asError(t, err)
	if e.Kind != KindNetwork {
		t.Errorf("Kind = %q", e.Kind)
	}
	msg := err.Error()
	if strings.Contains(msg, testKey) || strings.Contains(msg, url) || strings.Contains(msg, string(testAudio)) {
		t.Errorf("error leaks request details: %q", msg)
	}
}

func TestDParameter(t *testing.T) {
	cases := []struct{ name, engine, words, want string }{
		{"engine only", "-a-general", "", "grammarFileNames=-a-general"},
		{
			// The example from the AmiVoice manual: spaces become %20 (not "+")
			// and the word separator "|" becomes %7C.
			"documented example", "-a-general", "AmiVoice あみぼいす|AOI あおい",
			"grammarFileNames=-a-general profileWords=AmiVoice%20%E3%81%82%E3%81%BF%E3%81%BC%E3%81%84%E3%81%99%7CAOI%20%E3%81%82%E3%81%8A%E3%81%84",
		},
		{"plus and equals are escaped", "-a-general", "C++ しーぷらぷら|a=b えー", "grammarFileNames=-a-general profileWords=C%2B%2B%20%E3%81%97%E3%83%BC%E3%81%B7%E3%82%89%E3%81%B7%E3%82%89%7Ca%3Db%20%E3%81%88%E3%83%BC"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := dParameter(tc.engine, tc.words); got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestRecognizeSendsProfileWords(t *testing.T) {
	var gotD string
	var partNames []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		mr := multipart.NewReader(r.Body, params["boundary"])
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			data, _ := io.ReadAll(p)
			partNames = append(partNames, p.FormName())
			if p.FormName() == "d" {
				gotD = string(data)
			}
		}
		io.WriteString(w, `{"results":[{"confidence":0.9,"text":"Tauri"}],"text":"Tauri","code":"","message":""}`)
	}))
	defer srv.Close()

	base := newClient(srv.URL)
	c := base.WithProfileWords(" Tauri たうり|help_wanted へるぷうぉんてっど ")
	if _, err := c.Recognize(context.Background(), testAudio, "audio/webm"); err != nil {
		t.Fatalf("Recognize: %v", err)
	}
	want := "grammarFileNames=-a-general profileWords=Tauri%20%E3%81%9F%E3%81%86%E3%82%8A%7Chelp_wanted%20%E3%81%B8%E3%82%8B%E3%81%B7%E3%81%86%E3%81%89%E3%82%93%E3%81%A6%E3%81%A3%E3%81%A9"
	if gotD != want {
		t.Errorf("d =\n%q\nwant\n%q", gotD, want)
	}
	if len(partNames) != 2 || partNames[1] != "a" {
		t.Errorf("parts = %v; the audio part must stay last", partNames)
	}
	if base.profileWords != "" {
		t.Error("WithProfileWords must not modify the original client")
	}
}
