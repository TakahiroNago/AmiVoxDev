package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"amivoxdev/internal/config"
)

const testToken = "ghp_testtoken_ABC123"

func newTestClient(t *testing.T, h http.HandlerFunc, token string) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, config.NewSecret(token), nil)
}

func asError(t *testing.T, err error) *Error {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) {
		t.Fatalf("expected *Error, got %T: %v", err, err)
	}
	return e
}

func TestBuildIssueQuery(t *testing.T) {
	cases := []struct {
		name string
		in   IssueSearchParams
		want string
	}{
		{"good first issue in a language", IssueSearchParams{Language: "Rust", Labels: []string{"good first issue"}, State: "open"},
			`is:issue language:Rust label:"good first issue" state:open`},
		{"repo and keywords", IssueSearchParams{Keywords: "IME 入力", Repo: "tauri-apps/wry"},
			`IME 入力 is:issue repo:tauri-apps/wry`},
		{"help wanted", IssueSearchParams{Repo: "tauri-apps/tauri", Labels: []string{"help wanted"}},
			`is:issue repo:tauri-apps/tauri label:"help wanted"`},
		{"updated and comments", IssueSearchParams{Keywords: "security", UpdatedSince: "2026-11-01", MinComments: 3},
			`security is:issue updated:>=2026-11-01 comments:>=3`},
		{"multi-word language", IssueSearchParams{Language: "Jupyter Notebook", Labels: []string{"bug"}},
			`is:issue language:"Jupyter Notebook" label:bug`},
		{"quotes in keywords are neutralised", IssueSearchParams{Keywords: `crash "on start"  now`},
			`crash on start now is:issue`},
		{"quotes in labels are stripped", IssueSearchParams{Labels: []string{`bug" repo:evil/x "`}},
			`is:issue label:"bug repo:evil/x"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := BuildIssueQuery(tc.in)
			if err != nil {
				t.Fatalf("BuildIssueQuery: %v", err)
			}
			if got != tc.want {
				t.Errorf("got  %q\nwant %q", got, tc.want)
			}
		})
	}
}

func TestBuildIssueQueryRejectsInvalid(t *testing.T) {
	cases := map[string]IssueSearchParams{
		"no criteria":       {},
		"bad repo":          {Repo: "not-a-repo"},
		"repo with spaces":  {Repo: "owner/na me"},
		"repo traversal":    {Repo: "owner/.."},
		"bad state":         {Keywords: "x", State: "merged"},
		"bad date":          {Keywords: "x", UpdatedSince: "last week"},
		"impossible date":   {Keywords: "x", UpdatedSince: "2026-13-45"},
		"negative comments": {Keywords: "x", MinComments: -1},
		"bad language":      {Language: "rust label:x\""},
		"too many labels":   {Labels: []string{"a", "b", "c", "d", "e", "f"}},
		"label too long":    {Labels: []string{strings.Repeat("x", 51)}},
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := BuildIssueQuery(p)
			if e := asError(t, err); e.Kind != KindInvalidInput || e.Detail == "" {
				t.Errorf("got %+v", e)
			}
		})
	}
}

func TestBuildIssueQueryBoundsKeywordLength(t *testing.T) {
	q, err := BuildIssueQuery(IssueSearchParams{Keywords: strings.Repeat("あ", 500)})
	if err != nil {
		t.Fatal(err)
	}
	if n := len([]rune(strings.TrimSuffix(q, " is:issue"))); n != maxKeywordRunes {
		t.Errorf("keyword length = %d", n)
	}
}

func TestBuildRepoQuery(t *testing.T) {
	got, err := BuildRepoQuery(RepoSearchParams{Keywords: "webview", Language: "Rust", MinStars: 1000, PushedSince: "2026-10-01"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "webview language:Rust stars:>=1000 pushed:>=2026-10-01"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if _, err := BuildRepoQuery(RepoSearchParams{}); err == nil {
		t.Error("empty criteria must be rejected")
	}
	if _, err := BuildRepoQuery(RepoSearchParams{Keywords: "x", MinStars: -1}); err == nil {
		t.Error("negative stars must be rejected")
	}
}

func TestSearchIssues(t *testing.T) {
	var got *http.Request
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		io.WriteString(w, `{"total_count":42,"items":[
			{"number":101,"title":"IME composition broken","state":"open","html_url":"https://github.com/tauri-apps/wry/issues/101",
			 "repository_url":"https://api.github.com/repos/tauri-apps/wry","user":{"login":"alice"},"comments":4,
			 "created_at":"2026-11-01T00:00:00Z","updated_at":"2026-11-20T00:00:00Z",
			 "labels":[{"name":"good first issue"},{"name":"platform: Windows"}]},
			{"number":102,"title":"a pull request","state":"open","repository_url":"https://api.github.com/repos/tauri-apps/wry","pull_request":{}}
		]}`)
	}, testToken)

	res, err := c.SearchIssues(context.Background(), IssueSearchParams{
		Keywords: "IME", Repo: "tauri-apps/wry", State: "open", Sort: "updated", PerPage: 100, Page: 2,
	})
	if err != nil {
		t.Fatalf("SearchIssues: %v", err)
	}

	if got.URL.Path != "/search/issues" {
		t.Errorf("path = %q", got.URL.Path)
	}
	q := got.URL.Query()
	if q.Get("q") != "IME is:issue repo:tauri-apps/wry state:open" {
		t.Errorf("q = %q", q.Get("q"))
	}
	if q.Get("sort") != "updated" || q.Get("order") != "desc" {
		t.Errorf("sort = %q order = %q", q.Get("sort"), q.Get("order"))
	}
	if q.Get("per_page") != strconv.Itoa(MaxPerPage) || q.Get("page") != "2" {
		t.Errorf("per_page = %q page = %q", q.Get("per_page"), q.Get("page"))
	}
	if got.Header.Get("Authorization") != "Bearer "+testToken {
		t.Error("token not sent as Bearer")
	}
	if got.Header.Get("Accept") != "application/vnd.github+json" || got.Header.Get("X-GitHub-Api-Version") == "" || got.Header.Get("User-Agent") == "" {
		t.Errorf("headers = %v", got.Header)
	}

	if res.TotalCount != 42 || len(res.Items) != 1 {
		t.Fatalf("result = %+v (pull requests must be filtered out)", res)
	}
	it := res.Items[0]
	if it.Repo != "tauri-apps/wry" || it.Number != 101 || it.Author != "alice" || it.Comments != 4 {
		t.Errorf("item = %+v", it)
	}
	if len(it.Labels) != 2 || it.Labels[0] != "good first issue" {
		t.Errorf("labels = %v", it.Labels)
	}
}

func TestSearchWithoutTokenSendsNoAuthorization(t *testing.T) {
	var auth string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		io.WriteString(w, `{"total_count":0,"items":[]}`)
	}, "")
	res, err := c.SearchIssues(context.Background(), IssueSearchParams{Keywords: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if auth != "" {
		t.Errorf("Authorization = %q", auth)
	}
	if res.Items == nil {
		t.Error("Items must be an empty list, not null")
	}
}

func TestSearchIssuesInvalidInputDoesNotCallAPI(t *testing.T) {
	called := false
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { called = true }, testToken)
	if _, err := c.SearchIssues(context.Background(), IssueSearchParams{Repo: "bad"}); err == nil {
		t.Error("expected error")
	}
	if _, err := c.SearchIssues(context.Background(), IssueSearchParams{Keywords: "x", Sort: "random"}); err == nil {
		t.Error("expected error for bad sort")
	}
	if called {
		t.Error("API must not be called for invalid input")
	}
}

func TestSearchRepositories(t *testing.T) {
	var got *http.Request
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		io.WriteString(w, `{"total_count":1,"items":[{"full_name":"tauri-apps/tauri","description":"Build apps","html_url":"https://github.com/tauri-apps/tauri",
			"language":"Rust","stargazers_count":90000,"forks_count":2800,"open_issues_count":1200,"topics":["rust","webview"],
			"default_branch":"dev","has_issues":true,"pushed_at":"2026-11-29T00:00:00Z","license":{"spdx_id":"MIT"}}]}`)
	}, testToken)

	res, err := c.SearchRepositories(context.Background(), RepoSearchParams{Keywords: "tauri", Language: "Rust", Sort: "stars"})
	if err != nil {
		t.Fatal(err)
	}
	if got.URL.Path != "/search/repositories" || got.URL.Query().Get("q") != "tauri language:Rust" || got.URL.Query().Get("sort") != "stars" {
		t.Errorf("request = %s", got.URL.String())
	}
	r := res.Items[0]
	if r.FullName != "tauri-apps/tauri" || r.Stars != 90000 || r.License != "MIT" || len(r.Topics) != 2 || !r.HasIssues {
		t.Errorf("repo = %+v", r)
	}
}

func TestGetRepository(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/rust-lang/rust" {
			t.Errorf("path = %q", r.URL.Path)
		}
		io.WriteString(w, `{"full_name":"rust-lang/rust","html_url":"https://github.com/rust-lang/rust","permissions":{"push":true}}`)
	}, testToken)
	r, err := c.GetRepository(context.Background(), "rust-lang/rust")
	if err != nil {
		t.Fatal(err)
	}
	if r.FullName != "rust-lang/rust" || !r.ViewerCanPush || r.Topics == nil {
		t.Errorf("repo = %+v", r)
	}
}

func TestGetIssueWithComments(t *testing.T) {
	longBody := strings.Repeat("本", MaxBodyRunes+100)
	longComment := strings.Repeat("c", maxCommentRunes+50)
	var paths []string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/repos/tauri-apps/tauri/issues/7":
			json.NewEncoder(w).Encode(map[string]any{
				"number": 7, "title": "Crash", "state": "open", "html_url": "https://github.com/tauri-apps/tauri/issues/7",
				"body": longBody, "user": map[string]string{"login": "bob"}, "comments": 2,
				"labels": []map[string]string{{"name": "bug"}},
			})
		case "/repos/tauri-apps/tauri/issues/7/comments":
			if r.URL.Query().Get("per_page") != strconv.Itoa(MaxComments) {
				t.Errorf("per_page = %q", r.URL.Query().Get("per_page"))
			}
			json.NewEncoder(w).Encode([]map[string]any{
				{"body": "same here", "html_url": "https://github.com/c/1", "user": map[string]string{"login": "carol"}},
				{"body": longComment, "user": nil},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}, testToken)

	d, err := c.GetIssue(context.Background(), "tauri-apps/tauri", 7)
	if err != nil {
		t.Fatalf("GetIssue: %v", err)
	}
	if d.Repo != "tauri-apps/tauri" || d.Number != 7 || d.Author != "bob" {
		t.Errorf("issue = %+v", d.Issue)
	}
	if !d.BodyTruncated || len([]rune(d.Body)) != MaxBodyRunes {
		t.Errorf("body not truncated: %d runes", len([]rune(d.Body)))
	}
	if len(d.CommentList) != 2 || d.CommentList[0].Author != "carol" || d.CommentList[1].Author != "" {
		t.Errorf("comments = %+v", d.CommentList)
	}
	if len(d.CommentList[1].Body) != maxCommentRunes {
		t.Errorf("comment not truncated: %d", len(d.CommentList[1].Body))
	}
	if len(paths) != 2 {
		t.Errorf("paths = %v", paths)
	}
}

func TestGetIssueWithoutCommentsSkipsCommentCall(t *testing.T) {
	calls := 0
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		io.WriteString(w, `{"number":1,"title":"t","comments":0,"body":null}`)
	}, testToken)
	d, err := c.GetIssue(context.Background(), "o/r", 1)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || d.CommentList == nil || len(d.CommentList) != 0 {
		t.Errorf("calls = %d, comments = %v", calls, d.CommentList)
	}
	if _, err := c.GetIssue(context.Background(), "o/r", 0); err == nil {
		t.Error("issue number 0 must be rejected")
	}
}

func TestErrorClassification(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	cases := []struct {
		name       string
		status     int
		headers    map[string]string
		kind       ErrorKind
		retryAfter time.Duration
	}{
		{"unauthorized", 401, nil, KindUnauthorized, 0},
		{"forbidden", 403, map[string]string{"X-RateLimit-Remaining": "55"}, KindForbidden, 0},
		{"not found", 404, nil, KindNotFound, 0},
		{"gone", 410, nil, KindGone, 0},
		{"validation", 422, nil, KindValidation, 0},
		{"server error", 503, nil, KindService, 0},
		{"primary limit via 403", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(now.Add(90*time.Second).Unix(), 10)}, KindRateLimited, 90 * time.Second},
		{"secondary limit via 403", 403, map[string]string{"Retry-After": "30"}, KindRateLimited, 30 * time.Second},
		{"429", 429, nil, KindRateLimited, 0},
		{"429 with retry-after", 429, map[string]string{"Retry-After": "12"}, KindRateLimited, 12 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				for k, v := range tc.headers {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, `{"message":"error from github"}`)
			}, testToken)
			c.now = func() time.Time { return now }

			_, err := c.GetRepository(context.Background(), "o/r")
			e := asError(t, err)
			if e.Kind != tc.kind || e.HTTPStatus != tc.status {
				t.Errorf("got %+v, want kind %q", e, tc.kind)
			}
			if e.RetryAfter != tc.retryAfter {
				t.Errorf("RetryAfter = %v, want %v", e.RetryAfter, tc.retryAfter)
			}
		})
	}
}

func TestNetworkErrorDoesNotLeakToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close()
	c := NewClient(url, config.NewSecret(testToken), nil)

	_, err := c.GetRepository(context.Background(), "o/r")
	e := asError(t, err)
	if e.Kind != KindNetwork {
		t.Errorf("Kind = %q", e.Kind)
	}
	if strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), url) {
		t.Errorf("error leaks details: %q", err.Error())
	}
}

func TestTimeout(t *testing.T) {
	release := make(chan struct{})
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}, testToken)
	defer close(release)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := c.GetRepository(ctx, "o/r")
	if e := asError(t, err); e.Kind != KindTimeout {
		t.Errorf("Kind = %q", e.Kind)
	}
}

func TestCurrentUser(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user" {
			t.Errorf("path = %q", r.URL.Path)
		}
		io.WriteString(w, `{"login":"octocat"}`)
	}, testToken)
	u, err := c.CurrentUser(context.Background())
	if err != nil || u.Login != "octocat" {
		t.Errorf("user = %+v, err = %v", u, err)
	}

	noToken := NewClient("http://127.0.0.1:1", config.NewSecret(""), nil)
	_, err = noToken.CurrentUser(context.Background())
	if e := asError(t, err); e.Kind != KindNoToken {
		t.Errorf("Kind = %q", e.Kind)
	}
}

func TestCreateIssue(t *testing.T) {
	var method, path string
	var body map[string]string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"number":12,"html_url":"https://github.com/me/notes/issues/12"}`)
	}, testToken)

	created, err := c.CreateIssue(context.Background(), "me/notes", "  調査メモ  ", "本文")
	if err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}
	if method != http.MethodPost || path != "/repos/me/notes/issues" {
		t.Errorf("%s %s", method, path)
	}
	if body["title"] != "調査メモ" || body["body"] != "本文" || len(body) != 2 {
		t.Errorf("body = %v", body)
	}
	if created.Number != 12 || created.URL == "" || created.Repo != "me/notes" {
		t.Errorf("created = %+v", created)
	}
}

func TestCreateComment(t *testing.T) {
	var path string
	var body map[string]string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"html_url":"https://github.com/o/r/issues/5#issuecomment-1"}`)
	}, testToken)

	created, err := c.CreateComment(context.Background(), "o/r", 5, "I'd like to work on this.")
	if err != nil {
		t.Fatalf("CreateComment: %v", err)
	}
	if path != "/repos/o/r/issues/5/comments" || body["body"] != "I'd like to work on this." {
		t.Errorf("path = %q body = %v", path, body)
	}
	if created.Number != 5 || !strings.Contains(created.URL, "issuecomment") {
		t.Errorf("created = %+v", created)
	}
}

func TestWritesValidateAndRequireToken(t *testing.T) {
	called := false
	h := func(w http.ResponseWriter, r *http.Request) { called = true }
	c := newTestClient(t, h, testToken)
	ctx := context.Background()

	invalidCalls := map[string]func() error{
		"issue bad repo":     func() error { _, err := c.CreateIssue(ctx, "bad", "t", "b"); return err },
		"issue empty title":  func() error { _, err := c.CreateIssue(ctx, "o/r", "   ", "b"); return err },
		"issue long title":   func() error { _, err := c.CreateIssue(ctx, "o/r", strings.Repeat("t", 257), "b"); return err },
		"issue long body":    func() error { _, err := c.CreateIssue(ctx, "o/r", "t", strings.Repeat("b", 60001)); return err },
		"comment bad number": func() error { _, err := c.CreateComment(ctx, "o/r", 0, "b"); return err },
		"comment empty body": func() error { _, err := c.CreateComment(ctx, "o/r", 1, " \n "); return err },
	}
	for name, fn := range invalidCalls {
		t.Run(name, func(t *testing.T) {
			if e := asError(t, fn()); e.Kind != KindInvalidInput {
				t.Errorf("Kind = %q", e.Kind)
			}
		})
	}

	noToken := newTestClient(t, h, "")
	if _, err := noToken.CreateIssue(ctx, "o/r", "t", "b"); asError(t, err).Kind != KindNoToken {
		t.Error("CreateIssue without a token must fail with KindNoToken")
	}
	if _, err := noToken.CreateComment(ctx, "o/r", 1, "b"); asError(t, err).Kind != KindNoToken {
		t.Error("CreateComment without a token must fail with KindNoToken")
	}
	if called {
		t.Error("GitHub must not be called for invalid or unauthenticated writes")
	}
}
