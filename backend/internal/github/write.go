package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"
)

const (
	maxTitleRunes = 256
	// maxWriteBodyRunes stays below GitHub's 65536-character body limit.
	maxWriteBodyRunes = 60000
)

// Created describes something that was written to GitHub.
type Created struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// ValidateIssueInput checks the fields of a new issue without calling GitHub.
func ValidateIssueInput(repo, title, body string) error {
	if _, _, err := SplitRepo(repo); err != nil {
		return err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return invalid("Issueのタイトルを入力してください。")
	}
	if utf8.RuneCountInString(title) > maxTitleRunes {
		return invalid("Issueのタイトルが長すぎます（256文字まで）。")
	}
	if utf8.RuneCountInString(body) > maxWriteBodyRunes {
		return invalid("本文が長すぎます。")
	}
	return nil
}

// ValidateCommentInput checks the fields of a new comment without calling GitHub.
func ValidateCommentInput(repo string, number int, body string) error {
	if _, _, err := SplitRepo(repo); err != nil {
		return err
	}
	if number <= 0 {
		return invalid("Issue番号は1以上で指定してください。")
	}
	if strings.TrimSpace(body) == "" {
		return invalid("コメントの本文を入力してください。")
	}
	if utf8.RuneCountInString(body) > maxWriteBodyRunes {
		return invalid("本文が長すぎます。")
	}
	return nil
}

// CreateIssue creates an issue. Callers must have obtained the user's
// explicit approval first; this package does not enforce it.
func (c *Client) CreateIssue(ctx context.Context, repo, title, body string) (Created, error) {
	if err := ValidateIssueInput(repo, title, body); err != nil {
		return Created{}, err
	}
	if !c.HasToken() {
		return Created{}, &Error{Kind: KindNoToken}
	}
	owner, name, _ := SplitRepo(repo)
	in := map[string]string{"title": strings.TrimSpace(title), "body": body}
	var out struct {
		Number  int    `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := c.do(ctx, http.MethodPost, fmt.Sprintf("/repos/%s/%s/issues", owner, name), nil, in, &out); err != nil {
		return Created{}, err
	}
	return Created{Repo: owner + "/" + name, Number: out.Number, URL: out.HTMLURL}, nil
}

// CreateComment posts a comment on an issue. Callers must have obtained the
// user's explicit approval first; this package does not enforce it.
func (c *Client) CreateComment(ctx context.Context, repo string, number int, body string) (Created, error) {
	if err := ValidateCommentInput(repo, number, body); err != nil {
		return Created{}, err
	}
	if !c.HasToken() {
		return Created{}, &Error{Kind: KindNoToken}
	}
	owner, name, _ := SplitRepo(repo)
	in := map[string]string{"body": body}
	var out struct {
		HTMLURL string `json:"html_url"`
	}
	path := fmt.Sprintf("/repos/%s/%s/issues/%d/comments", owner, name, number)
	if err := c.do(ctx, http.MethodPost, path, nil, in, &out); err != nil {
		return Created{}, err
	}
	return Created{Repo: owner + "/" + name, Number: number, URL: out.HTMLURL}, nil
}
