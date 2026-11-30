// Package github is a small client for the parts of the GitHub REST API that
// AmiVoxDev uses.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"amivoxdev/internal/config"
)

const (
	apiVersion       = "2026-03-10"
	userAgent        = "AmiVoxDev"
	maxResponseBytes = 4 << 20
)

// ErrorKind classifies GitHub API failures.
type ErrorKind string

const (
	KindInvalidInput ErrorKind = "invalid_input"
	KindNoToken      ErrorKind = "no_token"
	KindUnauthorized ErrorKind = "unauthorized"
	KindForbidden    ErrorKind = "forbidden"
	KindNotFound     ErrorKind = "not_found"
	KindRateLimited  ErrorKind = "rate_limited"
	KindValidation   ErrorKind = "validation"
	KindGone         ErrorKind = "gone"
	KindTimeout      ErrorKind = "timeout"
	KindNetwork      ErrorKind = "network"
	KindService      ErrorKind = "service"
)

// Error is a GitHub API failure. It never contains the token.
type Error struct {
	Kind       ErrorKind
	HTTPStatus int
	// Detail is a short explanation for KindInvalidInput, safe to show.
	Detail string
	// RetryAfter is how long to wait when rate limited, if GitHub said.
	RetryAfter time.Duration
}

func (e *Error) Error() string {
	s := "github: " + string(e.Kind)
	if e.HTTPStatus != 0 {
		s += fmt.Sprintf(" (http %d)", e.HTTPStatus)
	}
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}

func invalid(detail string) *Error { return &Error{Kind: KindInvalidInput, Detail: detail} }

// UserMessage returns a Japanese explanation that is safe to show to the user.
func (e *Error) UserMessage() string {
	switch e.Kind {
	case KindInvalidInput:
		if e.Detail != "" {
			return e.Detail
		}
		return "GitHubへの指定内容が正しくありません。"
	case KindNoToken:
		return "GitHubトークンが設定されていません。.env の GITHUB_TOKEN を設定してください。"
	case KindUnauthorized:
		return "GitHubの認証に失敗しました。GITHUB_TOKEN が正しいか、有効期限が切れていないか確認してください。"
	case KindForbidden:
		return "GitHubに操作を拒否されました。トークンの権限、または対象リポジトリへのアクセス権を確認してください。"
	case KindNotFound:
		return "GitHub上で対象が見つかりませんでした。リポジトリ名やIssue番号を確認してください。"
	case KindGone:
		return "このリポジトリではIssue機能が無効になっています。"
	case KindRateLimited:
		if e.RetryAfter > 0 {
			return fmt.Sprintf("GitHub APIの利用制限に達しました。約%d秒後にもう一度お試しください。", int(e.RetryAfter.Seconds())+1)
		}
		return "GitHub APIの利用制限に達しました。1分ほど待ってからもう一度お試しください。"
	case KindValidation:
		return "GitHubがリクエストを受け付けませんでした。検索条件や入力内容を見直してください。"
	case KindTimeout:
		return "GitHubからの応答がタイムアウトしました。もう一度お試しください。"
	case KindNetwork:
		return "GitHubに接続できませんでした。ネットワーク接続を確認してください。"
	default:
		return "GitHub側でエラーが発生しました。時間をおいてもう一度お試しください。"
	}
}

// Client calls the GitHub REST API.
type Client struct {
	baseURL string
	token   config.Secret
	http    *http.Client
	now     func() time.Time
}

// NewClient builds a client. httpClient may be nil. Without a token only
// public data can be read, at GitHub's lower unauthenticated rate limit.
func NewClient(baseURL string, token config.Secret, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), token: token, http: httpClient, now: time.Now}
}

// HasToken reports whether a token is configured.
func (c *Client) HasToken() bool { return c.token.IsSet() }

// do performs one API call and decodes a JSON response into out.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, in, out any) error {
	u := c.baseURL + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return &Error{Kind: KindService}
		}
		body = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return &Error{Kind: KindService}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token.IsSet() {
		req.Header.Set("Authorization", "Bearer "+c.token.Reveal())
	}

	resp, err := c.http.Do(req)
	if err != nil {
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
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return &Error{Kind: KindNetwork}
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return c.classify(resp)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &Error{Kind: KindService, HTTPStatus: resp.StatusCode}
	}
	return nil
}

// classify maps an error response to an Error. GitHub answers both primary
// and secondary rate limits with 403 or 429, so the headers decide.
func (c *Client) classify(resp *http.Response) *Error {
	e := &Error{HTTPStatus: resp.StatusCode}
	status := resp.StatusCode

	if status == http.StatusForbidden || status == http.StatusTooManyRequests {
		retryAfter := resp.Header.Get("Retry-After")
		exhausted := resp.Header.Get("X-RateLimit-Remaining") == "0"
		if status == http.StatusTooManyRequests || retryAfter != "" || exhausted {
			e.Kind = KindRateLimited
			if secs, err := strconv.Atoi(retryAfter); err == nil && secs > 0 {
				e.RetryAfter = time.Duration(secs) * time.Second
			} else if reset, err := strconv.ParseInt(resp.Header.Get("X-RateLimit-Reset"), 10, 64); err == nil && exhausted {
				if wait := time.Unix(reset, 0).Sub(c.now()); wait > 0 {
					e.RetryAfter = wait
				}
			}
			return e
		}
	}

	switch status {
	case http.StatusUnauthorized:
		e.Kind = KindUnauthorized
	case http.StatusForbidden:
		e.Kind = KindForbidden
	case http.StatusNotFound:
		e.Kind = KindNotFound
	case http.StatusGone:
		e.Kind = KindGone
	case http.StatusUnprocessableEntity:
		e.Kind = KindValidation
	default:
		e.Kind = KindService
	}
	return e
}

// User is the authenticated account.
type User struct {
	Login string `json:"login"`
}

// CurrentUser returns the account the token belongs to.
func (c *Client) CurrentUser(ctx context.Context) (User, error) {
	if !c.HasToken() {
		return User{}, &Error{Kind: KindNoToken}
	}
	var u User
	if err := c.do(ctx, http.MethodGet, "/user", nil, nil, &u); err != nil {
		return User{}, err
	}
	return u, nil
}
