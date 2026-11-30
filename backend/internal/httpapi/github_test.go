package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"amivoxdev/internal/github"
)

// fakeGitHub stands in for GitHub so tests never call the real API.
type fakeGitHub struct {
	hasToken bool
	user     github.User
	err      error

	issues  github.IssueSearchResult
	repos   github.RepoSearchResult
	repo    github.Repository
	issue   github.IssueDetail
	created github.Created

	gotIssueParams github.IssueSearchParams
	gotRepoParams  github.RepoSearchParams
	gotRepo        string
	gotNumber      int
	gotTitle       string
	gotBody        string
	calls          []string
}

func (f *fakeGitHub) HasToken() bool { return f.hasToken }

func (f *fakeGitHub) CurrentUser(ctx context.Context) (github.User, error) {
	f.calls = append(f.calls, "current_user")
	return f.user, f.err
}

func (f *fakeGitHub) SearchIssues(ctx context.Context, p github.IssueSearchParams) (github.IssueSearchResult, error) {
	f.calls = append(f.calls, "search_issues")
	f.gotIssueParams = p
	return f.issues, f.err
}

func (f *fakeGitHub) SearchRepositories(ctx context.Context, p github.RepoSearchParams) (github.RepoSearchResult, error) {
	f.calls = append(f.calls, "search_repositories")
	f.gotRepoParams = p
	return f.repos, f.err
}

func (f *fakeGitHub) GetRepository(ctx context.Context, repo string) (github.Repository, error) {
	f.calls = append(f.calls, "get_repository")
	f.gotRepo = repo
	return f.repo, f.err
}

func (f *fakeGitHub) GetIssue(ctx context.Context, repo string, number int) (github.IssueDetail, error) {
	f.calls = append(f.calls, "get_issue")
	f.gotRepo, f.gotNumber = repo, number
	return f.issue, f.err
}

func (f *fakeGitHub) CreateIssue(ctx context.Context, repo, title, body string) (github.Created, error) {
	f.calls = append(f.calls, "create_issue")
	f.gotRepo, f.gotTitle, f.gotBody = repo, title, body
	return f.created, f.err
}

func (f *fakeGitHub) CreateComment(ctx context.Context, repo string, number int, body string) (github.Created, error) {
	f.calls = append(f.calls, "create_comment")
	f.gotRepo, f.gotNumber, f.gotBody = repo, number, body
	return f.created, f.err
}

func (f *fakeGitHub) wrote() bool {
	for _, c := range f.calls {
		if c == "create_issue" || c == "create_comment" {
			return true
		}
	}
	return false
}

func get(h http.Handler, target string) *httptest.ResponseRecorder {
	return do(h, httptest.NewRequest(http.MethodGet, target, nil))
}

func TestSearchIssuesEndpoint(t *testing.T) {
	gh := &fakeGitHub{issues: github.IssueSearchResult{
		Query: "q", TotalCount: 1,
		Items: []github.Issue{{Repo: "tauri-apps/tauri", Number: 9, Title: "Fix docs", Labels: []string{"good first issue"}}},
	}}
	h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: &fakeTranscriber{}, GitHub: gh})

	rec := get(h, "/api/github/issues/search?q=docs&repo=tauri-apps/tauri&language=Rust&labels=good+first+issue,+help+wanted&state=open&updated_since=2026-11-01&min_comments=2&sort=updated&page=3")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	p := gh.gotIssueParams
	if p.Keywords != "docs" || p.Repo != "tauri-apps/tauri" || p.Language != "Rust" || p.State != "open" ||
		p.UpdatedSince != "2026-11-01" || p.MinComments != 2 || p.Sort != "updated" || p.Page != 3 {
		t.Errorf("params = %+v", p)
	}
	if len(p.Labels) != 2 || p.Labels[0] != "good first issue" || p.Labels[1] != "help wanted" {
		t.Errorf("labels = %v", p.Labels)
	}
	var body github.IssueSearchResult
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.TotalCount != 1 || body.Items[0].Number != 9 {
		t.Errorf("body = %+v", body)
	}
}

func TestSearchEndpointsRejectBadNumbers(t *testing.T) {
	gh := &fakeGitHub{}
	h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: &fakeTranscriber{}, GitHub: gh})
	for _, target := range []string{
		"/api/github/issues/search?q=x&min_comments=abc",
		"/api/github/issues/search?q=x&page=-1",
		"/api/github/repos/search?q=x&min_stars=1e9",
		"/api/github/repos/o/r/issues/zero",
		"/api/github/repos/o/r/issues/0",
	} {
		rec := get(h, target)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d", target, rec.Code)
		}
	}
	if len(gh.calls) != 0 {
		t.Errorf("GitHub must not be called: %v", gh.calls)
	}
}

func TestSearchReposEndpoint(t *testing.T) {
	gh := &fakeGitHub{repos: github.RepoSearchResult{TotalCount: 1, Items: []github.Repository{{FullName: "tauri-apps/wry"}}}}
	h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: &fakeTranscriber{}, GitHub: gh})

	rec := get(h, "/api/github/repos/search?q=webview&language=Rust&min_stars=500&pushed_since=2026-10-01&sort=stars")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	p := gh.gotRepoParams
	if p.Keywords != "webview" || p.Language != "Rust" || p.MinStars != 500 || p.PushedSince != "2026-10-01" || p.Sort != "stars" {
		t.Errorf("params = %+v", p)
	}
}

func TestGetRepoAndIssueEndpoints(t *testing.T) {
	gh := &fakeGitHub{
		repo:  github.Repository{FullName: "rust-lang/rust"},
		issue: github.IssueDetail{Issue: github.Issue{Repo: "rust-lang/rust", Number: 77}, Body: "body"},
	}
	h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: &fakeTranscriber{}, GitHub: gh})

	rec := get(h, "/api/github/repos/rust-lang/rust")
	if rec.Code != http.StatusOK || gh.gotRepo != "rust-lang/rust" {
		t.Errorf("repo: status = %d repo = %q", rec.Code, gh.gotRepo)
	}
	rec = get(h, "/api/github/repos/rust-lang/rust/issues/77")
	if rec.Code != http.StatusOK || gh.gotNumber != 77 {
		t.Errorf("issue: status = %d number = %d", rec.Code, gh.gotNumber)
	}
	if !strings.Contains(rec.Body.String(), `"body":"body"`) {
		t.Errorf("body = %s", rec.Body.String())
	}
}

func TestGitHubErrorMapping(t *testing.T) {
	cases := []struct {
		err    *github.Error
		status int
		code   string
	}{
		{&github.Error{Kind: github.KindInvalidInput, Detail: "リポジトリは owner/name の形式で指定してください。"}, 400, "github_invalid_input"},
		{&github.Error{Kind: github.KindNoToken}, 503, "github_no_token"},
		{&github.Error{Kind: github.KindUnauthorized}, 502, "github_unauthorized"},
		{&github.Error{Kind: github.KindForbidden}, 502, "github_forbidden"},
		{&github.Error{Kind: github.KindNotFound}, 404, "github_not_found"},
		{&github.Error{Kind: github.KindRateLimited, RetryAfter: 30 * time.Second}, 429, "github_rate_limited"},
		{&github.Error{Kind: github.KindValidation}, 422, "github_validation"},
		{&github.Error{Kind: github.KindTimeout}, 504, "github_timeout"},
		{&github.Error{Kind: github.KindNetwork}, 502, "github_network"},
		{&github.Error{Kind: github.KindService}, 502, "github_service"},
	}
	for _, tc := range cases {
		t.Run(string(tc.err.Kind), func(t *testing.T) {
			gh := &fakeGitHub{err: tc.err}
			h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: &fakeTranscriber{}, GitHub: gh})
			rec := get(h, "/api/github/issues/search?q=x")
			if rec.Code != tc.status {
				t.Errorf("status = %d, want %d", rec.Code, tc.status)
			}
			e := decodeError(t, rec)
			if e.Code != tc.code || !containsJapanese(e.Message) {
				t.Errorf("error = %+v", e)
			}
			if tc.err.Kind == github.KindRateLimited && rec.Header().Get("Retry-After") != "31" {
				t.Errorf("Retry-After = %q", rec.Header().Get("Retry-After"))
			}
		})
	}
}

func TestStatusChecksGitHubConnection(t *testing.T) {
	t.Run("connected", func(t *testing.T) {
		gh := &fakeGitHub{hasToken: true, user: github.User{Login: "octocat"}}
		h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: &fakeTranscriber{configured: true}, GitHub: gh})
		var body statusResponse
		json.Unmarshal(get(h, "/api/status").Body.Bytes(), &body)
		if !body.GitHub.Configured || body.GitHub.Connected == nil || !*body.GitHub.Connected || body.GitHub.Detail != "@octocat" {
			t.Errorf("github = %+v", body.GitHub)
		}
		if !body.AmiVoice.Configured || body.AmiVoice.Connected != nil {
			t.Errorf("amivoice = %+v", body.AmiVoice)
		}
	})

	t.Run("bad token", func(t *testing.T) {
		gh := &fakeGitHub{hasToken: true, err: &github.Error{Kind: github.KindUnauthorized}}
		h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: &fakeTranscriber{}, GitHub: gh})
		var body statusResponse
		json.Unmarshal(get(h, "/api/status").Body.Bytes(), &body)
		if body.GitHub.Connected == nil || *body.GitHub.Connected || !containsJapanese(body.GitHub.Error) {
			t.Errorf("github = %+v", body.GitHub)
		}
	})

	t.Run("no token", func(t *testing.T) {
		gh := &fakeGitHub{}
		h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: &fakeTranscriber{}, GitHub: gh})
		var body statusResponse
		json.Unmarshal(get(h, "/api/status").Body.Bytes(), &body)
		if body.GitHub.Configured || body.GitHub.Connected != nil {
			t.Errorf("github = %+v", body.GitHub)
		}
		if len(gh.calls) != 0 {
			t.Error("GitHub must not be called without a token")
		}
	})
}

func TestReadEndpointsNeverWrite(t *testing.T) {
	gh := &fakeGitHub{hasToken: true}
	h, _ := newTestServerWith(t, testConfig(), Deps{Transcriber: &fakeTranscriber{}, GitHub: gh})
	for _, target := range []string{
		"/api/status",
		"/api/github/issues/search?q=x",
		"/api/github/repos/search?q=x",
		"/api/github/repos/o/r",
		"/api/github/repos/o/r/issues/1",
	} {
		get(h, target)
	}
	if gh.wrote() {
		t.Errorf("read endpoints performed a write: %v", gh.calls)
	}
	// There is no route that writes to GitHub with a plain POST to these paths.
	for _, target := range []string{"/api/github/repos/o/r/issues", "/api/github/repos/o/r/issues/1/comments"} {
		rec := do(h, httptest.NewRequest(http.MethodPost, target, strings.NewReader(`{"title":"x","body":"y"}`)))
		if rec.Code < 400 {
			t.Errorf("POST %s: status = %d", target, rec.Code)
		}
	}
	if gh.wrote() {
		t.Errorf("a write reached GitHub without confirmation: %v", gh.calls)
	}
}
