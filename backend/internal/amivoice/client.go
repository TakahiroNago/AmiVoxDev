// Package amivoice is a client for the AmiVoice API synchronous HTTP
// interface (https://docs.amivoice.com/amivoice-api/manual/sync-http-interface).
package amivoice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"

	"amivoxdev/internal/config"
)

// MaxAudioBytes is the documented upper limit of audio data per request for
// the synchronous HTTP interface.
const MaxAudioBytes = 16_777_215

const maxResponseBytes = 1 << 20

// ErrorKind classifies recognition failures so callers can show a suitable
// message without depending on AmiVoice's wire format.
type ErrorKind string

const (
	KindNotConfigured     ErrorKind = "not_configured"
	KindAuth              ErrorKind = "auth"
	KindUnsupportedFormat ErrorKind = "unsupported_format"
	KindTooLarge          ErrorKind = "too_large"
	KindEmptyAudio        ErrorKind = "empty_audio"
	KindNoSpeech          ErrorKind = "no_speech"
	KindBusy              ErrorKind = "busy"
	KindRateLimited       ErrorKind = "rate_limited"
	KindTimeout           ErrorKind = "timeout"
	KindNetwork           ErrorKind = "network"
	KindService           ErrorKind = "service"
)

// Error is a recognition failure. It never contains the API key or audio.
type Error struct {
	Kind ErrorKind
	// Code is the one-character AmiVoice response code, if the service
	// returned one.
	Code string
	// HTTPStatus is the upstream HTTP status, if it was not 200.
	HTTPStatus int
}

func (e *Error) Error() string {
	switch {
	case e.Code != "":
		return fmt.Sprintf("amivoice: %s (code %q)", e.Kind, e.Code)
	case e.HTTPStatus != 0:
		return fmt.Sprintf("amivoice: %s (http %d)", e.Kind, e.HTTPStatus)
	default:
		return fmt.Sprintf("amivoice: %s", e.Kind)
	}
}

// Retryable reports whether sending the same audio again may succeed.
// Per the AmiVoice documentation, client-side errors return the same result
// on retry, while infrastructure errors may clear up.
func (e *Error) Retryable() bool {
	switch e.Kind {
	case KindBusy, KindRateLimited, KindTimeout, KindNetwork, KindService:
		return true
	}
	return false
}

// Result is a successful recognition.
type Result struct {
	Text        string
	Confidence  float64
	UtteranceID string
}

// Client calls the AmiVoice synchronous HTTP interface.
type Client struct {
	endpoint     string
	engine       string
	profileWords string
	apiKey       config.Secret
	http         *http.Client
}

// NewClient builds a client. httpClient may be nil.
func NewClient(endpoint, engine string, apiKey config.Secret, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 90 * time.Second}
	}
	return &Client{endpoint: endpoint, engine: engine, apiKey: apiKey, http: httpClient}
}

// WithProfileWords returns a copy of the client that registers words for each
// request. words is the raw profileWords value ("表記 読み|表記 読み"); empty
// turns registration off. Without a profileId the words apply to that request
// only and are not stored by the service.
func (c *Client) WithProfileWords(words string) *Client {
	cp := *c
	cp.profileWords = strings.TrimSpace(words)
	return &cp
}

// Configured reports whether an API key is set.
func (c *Client) Configured() bool { return c.apiKey.IsSet() }

type apiResponse struct {
	Results []struct {
		Confidence float64 `json:"confidence"`
		Text       string  `json:"text"`
	} `json:"results"`
	UtteranceID string `json:"utteranceid"`
	Text        string `json:"text"`
	Code        string `json:"code"`
	Message     string `json:"message"`
}

// Recognize sends audio held in memory and returns the recognized text.
// The audio must be in a container with a header (WebM/Opus, Ogg/Opus, WAV,
// MP3, FLAC), so no explicit format name is sent. The audio is never written
// to disk or logged.
func (c *Client) Recognize(ctx context.Context, audio []byte, contentType string) (Result, error) {
	if !c.Configured() {
		return Result{}, &Error{Kind: KindNotConfigured}
	}
	if len(audio) == 0 {
		return Result{}, &Error{Kind: KindEmptyAudio}
	}
	if len(audio) > MaxAudioBytes {
		return Result{}, &Error{Kind: KindTooLarge}
	}

	body, formContentType, err := buildForm(dParameter(c.engine, c.profileWords), audio, contentType)
	if err != nil {
		return Result{}, &Error{Kind: KindService}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, body)
	if err != nil {
		return Result{}, &Error{Kind: KindService}
	}
	req.Header.Set("Content-Type", formContentType)
	// The key travels in the Authorization header, not in the form or the
	// query string, so it cannot end up in URLs or request-body dumps.
	req.Header.Set("Authorization", "Bearer "+c.apiKey.Reveal())

	resp, err := c.http.Do(req)
	if err != nil {
		// The underlying error is dropped on purpose: *url.Error embeds the
		// request URL, and nothing from the transport should reach logs.
		if errors.Is(err, context.DeadlineExceeded) || isTimeout(err) {
			return Result{}, &Error{Kind: KindTimeout}
		}
		if errors.Is(err, context.Canceled) {
			return Result{}, context.Canceled
		}
		return Result{}, &Error{Kind: KindNetwork}
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return Result{}, &Error{Kind: KindNetwork}
	}

	if resp.StatusCode != http.StatusOK {
		return Result{}, &Error{Kind: kindForHTTPStatus(resp.StatusCode), HTTPStatus: resp.StatusCode}
	}

	var parsed apiResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return Result{}, &Error{Kind: KindService}
	}
	if parsed.Code != "" {
		return Result{}, &Error{Kind: kindForCode(parsed.Code), Code: parsed.Code}
	}
	text := strings.TrimSpace(parsed.Text)
	if text == "" {
		return Result{}, &Error{Kind: KindNoSpeech}
	}

	res := Result{Text: text, UtteranceID: parsed.UtteranceID}
	if len(parsed.Results) > 0 {
		res.Confidence = parsed.Results[0].Confidence
	}
	return res, nil
}

// dParameter builds the "d" field: space-separated key=value pairs whose
// values are URL-encoded with spaces as %20, not "+".
// https://docs.amivoice.com/amivoice-api/manual/sync-http-interface
func dParameter(engine, profileWords string) string {
	d := "grammarFileNames=" + encodeValue(engine)
	if profileWords != "" {
		d += " profileWords=" + encodeValue(profileWords)
	}
	return d
}

func encodeValue(v string) string {
	return strings.ReplaceAll(url.QueryEscape(v), "+", "%20")
}

// buildForm creates the multipart body. AmiVoice requires the audio part to
// be the last part; parameters after it are ignored.
func buildForm(d string, audio []byte, contentType string) (*bytes.Buffer, string, error) {
	var buf bytes.Buffer
	buf.Grow(len(audio) + 1024)
	w := multipart.NewWriter(&buf)

	if err := w.WriteField("d", d); err != nil {
		return nil, "", err
	}

	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", `form-data; name="a"; filename="audio"`)
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	h.Set("Content-Type", contentType)
	part, err := w.CreatePart(h)
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(audio); err != nil {
		return nil, "", err
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	return &buf, w.FormDataContentType(), nil
}

// kindForCode maps the documented one-character response codes.
// https://docs.amivoice.com/amivoice-api/manual/response-code-and-message
func kindForCode(code string) ErrorKind {
	switch code {
	case "-":
		return KindAuth
	case "+":
		return KindUnsupportedFormat
	case "%":
		return KindTooLarge
	case ">":
		return KindEmptyAudio
	case "o":
		return KindNoSpeech
	case "b":
		return KindBusy
	case "$":
		return KindTimeout
	default: // "!", "<", "#", "?", "x", "c" and anything undocumented
		return KindService
	}
}

func kindForHTTPStatus(status int) ErrorKind {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return KindAuth
	case status == http.StatusRequestEntityTooLarge:
		return KindTooLarge
	case status == http.StatusUnsupportedMediaType:
		return KindUnsupportedFormat
	case status == http.StatusTooManyRequests:
		return KindRateLimited
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout:
		return KindTimeout
	default:
		return KindService
	}
}

func isTimeout(err error) bool {
	var t interface{ Timeout() bool }
	return errors.As(err, &t) && t.Timeout()
}
