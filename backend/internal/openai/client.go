// Package openai is a minimal streaming client for the OpenAI Responses API
// with function calling.
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"amivoxdev/internal/config"
)

const (
	maxEventBytes    = 8 << 20
	maxErrorBytes    = 64 << 10
	maxOutputTokens  = 8192
	responseHeaderTO = 60 * time.Second
)

// ErrorKind classifies OpenAI API failures.
type ErrorKind string

const (
	KindNotConfigured ErrorKind = "not_configured"
	KindAuth          ErrorKind = "auth"
	KindRateLimited   ErrorKind = "rate_limited"
	KindQuota         ErrorKind = "quota"
	KindModelNotFound ErrorKind = "model_not_found"
	KindBadRequest    ErrorKind = "bad_request"
	KindIncomplete    ErrorKind = "incomplete"
	KindTimeout       ErrorKind = "timeout"
	KindNetwork       ErrorKind = "network"
	KindService       ErrorKind = "service"
)

// Error is an OpenAI API failure. It never contains the API key, and it does
// not carry the upstream message, which can echo parts of the request.
type Error struct {
	Kind       ErrorKind
	HTTPStatus int
	// Code is OpenAI's machine-readable error code, if any.
	Code string
}

func (e *Error) Error() string {
	s := "openai: " + string(e.Kind)
	if e.HTTPStatus != 0 {
		s += fmt.Sprintf(" (http %d)", e.HTTPStatus)
	}
	if e.Code != "" {
		s += " code=" + e.Code
	}
	return s
}

// UserMessage returns a Japanese explanation that is safe to show to the user.
func (e *Error) UserMessage() string {
	switch e.Kind {
	case KindNotConfigured:
		return "OpenAI APIキーが設定されていません。.env の OPENAI_API_KEY を設定してください。"
	case KindAuth:
		return "OpenAI APIの認証に失敗しました。OPENAI_API_KEY が正しいか確認してください。"
	case KindRateLimited:
		return "OpenAI APIの利用制限に達しました。少し待ってからもう一度お試しください。"
	case KindQuota:
		return "OpenAI APIの利用枠（残高または上限）を使い切っています。OpenAIの請求設定を確認してください。"
	case KindModelNotFound:
		return "指定されたモデルを利用できません。.env の OPENAI_MODEL を確認してください。"
	case KindBadRequest:
		return "OpenAI APIがリクエストを受け付けませんでした。会話を新しく始めてもう一度お試しください。"
	case KindIncomplete:
		return "回答が長くなりすぎたため途中で打ち切られました。質問を絞ってもう一度お試しください。"
	case KindTimeout:
		return "AIの応答がタイムアウトしました。もう一度お試しください。"
	case KindNetwork:
		return "OpenAI APIに接続できませんでした。ネットワーク接続を確認してください。"
	default:
		return "OpenAI API側でエラーが発生しました。時間をおいてもう一度お試しください。"
	}
}

// Tool is a function the model may call.
type Tool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      bool            `json:"strict"`
}

// FunctionTool builds a strict function tool from a JSON Schema.
func FunctionTool(name, description, schema string) Tool {
	return Tool{Type: "function", Name: name, Description: description, Parameters: json.RawMessage(schema), Strict: true}
}

// FunctionCall is a tool call requested by the model.
type FunctionCall struct {
	CallID    string
	Name      string
	Arguments string
}

// Request is one model turn.
type Request struct {
	Instructions string
	Input        []json.RawMessage
	Tools        []Tool
}

// Usage is the token usage reported for a response.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// Result is a completed model turn.
type Result struct {
	// Output holds every output item verbatim, including reasoning items, so
	// the caller can append them to the next request's input unchanged.
	Output []json.RawMessage
	Calls  []FunctionCall
	Text   string
	Usage  Usage
}

// UserMessage builds a user input item.
func UserMessage(text string) json.RawMessage {
	return mustJSON(map[string]string{"role": "user", "content": text})
}

// FunctionOutput builds the input item that returns a tool result.
func FunctionOutput(callID, output string) json.RawMessage {
	return mustJSON(map[string]string{"type": "function_call_output", "call_id": callID, "output": output})
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic("openai: marshal: " + err.Error())
	}
	return b
}

// Client calls the OpenAI Responses API.
type Client struct {
	baseURL string
	model   string
	apiKey  config.Secret
	http    *http.Client
}

// NewClient builds a client. httpClient may be nil.
func NewClient(baseURL, model string, apiKey config.Secret, httpClient *http.Client) *Client {
	if httpClient == nil {
		// No overall timeout: responses are streamed. Callers bound each run
		// with a context deadline; the transport bounds the wait for headers.
		httpClient = &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
			TLSHandshakeTimeout:   15 * time.Second,
			ResponseHeaderTimeout: responseHeaderTO,
			ForceAttemptHTTP2:     true,
		}}
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), model: model, apiKey: apiKey, http: httpClient}
}

// Configured reports whether an API key is set.
func (c *Client) Configured() bool { return c.apiKey.IsSet() }

// Model returns the configured model ID.
func (c *Client) Model() string { return c.model }

func (c *Client) newRequest(ctx context.Context, method, path string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, &Error{Kind: KindService}
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey.Reveal())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func transportError(err error) error {
	// The transport error is dropped: it embeds the request URL.
	var t interface{ Timeout() bool }
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &t) && t.Timeout():
		return &Error{Kind: KindTimeout}
	default:
		return &Error{Kind: KindNetwork}
	}
}

type apiErrorBody struct {
	Error struct {
		Type string `json:"type"`
		Code any    `json:"code"`
	} `json:"error"`
}

func classifyHTTP(resp *http.Response) *Error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBytes))
	var body apiErrorBody
	_ = json.Unmarshal(raw, &body)
	code, _ := body.Error.Code.(string)
	return classify(resp.StatusCode, body.Error.Type, code)
}

func classify(status int, errType, code string) *Error {
	e := &Error{HTTPStatus: status, Code: code}
	quota := errType == "insufficient_quota" || code == "insufficient_quota" ||
		code == "credit_balance_exhausted" || strings.HasSuffix(code, "_limit_exceeded") && code != "rate_limit_exceeded"
	switch {
	case status == http.StatusUnauthorized:
		e.Kind = KindAuth
	case quota:
		e.Kind = KindQuota
	case status == http.StatusTooManyRequests || code == "rate_limit_exceeded":
		e.Kind = KindRateLimited
	case status == http.StatusNotFound || code == "model_not_found":
		e.Kind = KindModelNotFound
	case status == http.StatusForbidden:
		e.Kind = KindAuth
	case status >= 400 && status < 500:
		e.Kind = KindBadRequest
	default:
		e.Kind = KindService
	}
	return e
}

// Check verifies the key and that the configured model exists. It does not
// generate tokens.
func (c *Client) Check(ctx context.Context) error {
	if !c.Configured() {
		return &Error{Kind: KindNotConfigured}
	}
	req, err := c.newRequest(ctx, http.MethodGet, "/models/"+url.PathEscape(c.model), nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return transportError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return classifyHTTP(resp)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBytes))
	return nil
}

type requestBody struct {
	Model           string            `json:"model"`
	Instructions    string            `json:"instructions,omitempty"`
	Input           []json.RawMessage `json:"input"`
	Tools           []Tool            `json:"tools,omitempty"`
	Stream          bool              `json:"stream"`
	Store           bool              `json:"store"`
	Include         []string          `json:"include"`
	MaxOutputTokens int               `json:"max_output_tokens"`
}

type streamEvent struct {
	Type     string          `json:"type"`
	Delta    string          `json:"delta"`
	Item     json.RawMessage `json:"item"`
	Response *struct {
		Output            []json.RawMessage `json:"output"`
		Usage             Usage             `json:"usage"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Error *struct {
			Code string `json:"code"`
		} `json:"error"`
	} `json:"response"`
	// Top-level fields of the "error" event.
	Code    string `json:"code"`
	ErrorOb *struct {
		Type string `json:"type"`
		Code string `json:"code"`
	} `json:"error"`
}

type outputItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

// Respond runs one streamed model turn. onDelta receives assistant text as it
// is generated and may be nil.
//
// The request is stateless (store=false): nothing is kept on OpenAI's side
// between turns, and encrypted reasoning content is requested so reasoning
// items can be passed back verbatim on the next turn.
func (c *Client) Respond(ctx context.Context, r Request, onDelta func(string)) (Result, error) {
	if !c.Configured() {
		return Result{}, &Error{Kind: KindNotConfigured}
	}
	payload, err := json.Marshal(requestBody{
		Model:           c.model,
		Instructions:    r.Instructions,
		Input:           r.Input,
		Tools:           r.Tools,
		Stream:          true,
		Store:           false,
		Include:         []string{"reasoning.encrypted_content"},
		MaxOutputTokens: maxOutputTokens,
	})
	if err != nil {
		return Result{}, &Error{Kind: KindService}
	}

	req, err := c.newRequest(ctx, http.MethodPost, "/responses", bytes.NewReader(payload))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.http.Do(req)
	if err != nil {
		return Result{}, transportError(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Result{}, classifyHTTP(resp)
	}

	var (
		items     []json.RawMessage
		final     []json.RawMessage
		usage     Usage
		completed bool
	)

	err = readSSE(resp.Body, func(data []byte) error {
		var ev streamEvent
		if err := json.Unmarshal(data, &ev); err != nil {
			return nil // ignore events we cannot parse
		}
		switch ev.Type {
		case "response.output_text.delta":
			if onDelta != nil && ev.Delta != "" {
				onDelta(ev.Delta)
			}
		case "response.output_item.done":
			if len(ev.Item) > 0 {
				items = append(items, ev.Item)
			}
		case "response.completed":
			completed = true
			if ev.Response != nil {
				final = ev.Response.Output
				usage = ev.Response.Usage
			}
			return errStreamDone
		case "response.incomplete":
			return &Error{Kind: KindIncomplete}
		case "response.failed":
			code := ""
			if ev.Response != nil && ev.Response.Error != nil {
				code = ev.Response.Error.Code
			}
			return classify(0, "", code)
		case "error":
			code, typ := ev.Code, ""
			if ev.ErrorOb != nil {
				code, typ = ev.ErrorOb.Code, ev.ErrorOb.Type
			}
			return classify(0, typ, code)
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStreamDone) {
		var oe *Error
		if errors.As(err, &oe) {
			return Result{}, oe
		}
		return Result{}, transportError(err)
	}
	if !completed {
		// The stream ended without a terminal event.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Result{}, transportError(ctxErr)
		}
		return Result{}, &Error{Kind: KindNetwork}
	}

	// The completed response is authoritative; fall back to the items seen.
	if len(final) > 0 {
		items = final
	}
	res := Result{Output: items, Usage: usage}
	var text strings.Builder
	for _, raw := range items {
		var it outputItem
		if json.Unmarshal(raw, &it) != nil {
			continue
		}
		switch it.Type {
		case "function_call":
			res.Calls = append(res.Calls, FunctionCall{CallID: it.CallID, Name: it.Name, Arguments: it.Arguments})
		case "message":
			for _, part := range it.Content {
				if part.Type == "output_text" {
					text.WriteString(part.Text)
				}
			}
		}
	}
	res.Text = text.String()
	return res, nil
}

var errStreamDone = errors.New("stream done")

// readSSE calls fn with the data payload of each server-sent event.
func readSSE(r io.Reader, fn func(data []byte) error) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var data bytes.Buffer
	flush := func() error {
		if data.Len() == 0 {
			return nil
		}
		payload := bytes.TrimSuffix(data.Bytes(), []byte("\n"))
		defer data.Reset()
		if bytes.Equal(payload, []byte("[DONE]")) {
			return nil
		}
		return fn(payload)
	}
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimRight(line, "\r\n")
			switch {
			case len(line) == 0:
				if ferr := flush(); ferr != nil {
					return ferr
				}
			case bytes.HasPrefix(line, []byte("data:")):
				if data.Len()+len(line) > maxEventBytes {
					return &Error{Kind: KindService}
				}
				data.Write(bytes.TrimPrefix(bytes.TrimPrefix(line, []byte("data:")), []byte(" ")))
				data.WriteByte('\n')
			}
			// "event:", "id:", "retry:" and comment lines are not needed:
			// every data payload carries its own "type".
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return flush()
			}
			return err
		}
	}
}
