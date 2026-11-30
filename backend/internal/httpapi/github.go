package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"amivoxdev/internal/github"
)

// GitHub is the part of the GitHub client the API uses.
type GitHub interface {
	HasToken() bool
	CurrentUser(ctx context.Context) (github.User, error)
	SearchIssues(ctx context.Context, p github.IssueSearchParams) (github.IssueSearchResult, error)
	SearchRepositories(ctx context.Context, p github.RepoSearchParams) (github.RepoSearchResult, error)
	GetRepository(ctx context.Context, repo string) (github.Repository, error)
	GetIssue(ctx context.Context, repo string, number int) (github.IssueDetail, error)
	CreateIssue(ctx context.Context, repo, title, body string) (github.Created, error)
	CreateComment(ctx context.Context, repo string, number int, body string) (github.Created, error)
}

const githubTimeout = 25 * time.Second

func githubHTTPStatus(kind github.ErrorKind) int {
	switch kind {
	case github.KindInvalidInput:
		return http.StatusBadRequest
	case github.KindNoToken:
		return http.StatusServiceUnavailable
	case github.KindNotFound, github.KindGone:
		return http.StatusNotFound
	case github.KindRateLimited:
		return http.StatusTooManyRequests
	case github.KindValidation:
		return http.StatusUnprocessableEntity
	case github.KindTimeout:
		return http.StatusGatewayTimeout
	default: // unauthorized and forbidden describe our token, not the caller
		return http.StatusBadGateway
	}
}

// writeGitHubError reports a GitHub failure. It returns false when the client
// has gone away and nothing was written.
func (s *Server) writeGitHubError(w http.ResponseWriter, op string, err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}
	var ge *github.Error
	if !errors.As(err, &ge) {
		ge = &github.Error{Kind: github.KindService}
	}
	if ge.Kind != github.KindInvalidInput {
		s.log.Warn("github request failed", "op", op, "kind", string(ge.Kind), "upstream_status", ge.HTTPStatus)
	}
	if ge.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(ge.RetryAfter.Seconds())+1))
	}
	writeError(w, githubHTTPStatus(ge.Kind), "github_"+string(ge.Kind), ge.UserMessage())
	return true
}

// intParam parses an optional non-negative integer query parameter.
func intParam(r *http.Request, name string) (int, bool) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 || n > 1_000_000_000 {
		return 0, false
	}
	return n, true
}

func splitLabels(v string) []string {
	var out []string
	for _, l := range strings.Split(v, ",") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func badParam(w http.ResponseWriter, name string) {
	writeError(w, http.StatusBadRequest, "invalid_parameter", name+" の値が正しくありません。")
}

func (s *Server) handleSearchIssues(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	minComments, ok := intParam(r, "min_comments")
	if !ok {
		badParam(w, "min_comments")
		return
	}
	page, ok := intParam(r, "page")
	if !ok {
		badParam(w, "page")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), githubTimeout)
	defer cancel()

	res, err := s.github.SearchIssues(ctx, github.IssueSearchParams{
		Keywords:     q.Get("q"),
		Repo:         q.Get("repo"),
		Language:     q.Get("language"),
		Labels:       splitLabels(q.Get("labels")),
		State:        q.Get("state"),
		UpdatedSince: q.Get("updated_since"),
		MinComments:  minComments,
		Sort:         q.Get("sort"),
		Page:         page,
	})
	if err != nil {
		s.writeGitHubError(w, "search_issues", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSearchRepos(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	minStars, ok := intParam(r, "min_stars")
	if !ok {
		badParam(w, "min_stars")
		return
	}
	page, ok := intParam(r, "page")
	if !ok {
		badParam(w, "page")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), githubTimeout)
	defer cancel()

	res, err := s.github.SearchRepositories(ctx, github.RepoSearchParams{
		Keywords:    q.Get("q"),
		Language:    q.Get("language"),
		MinStars:    minStars,
		PushedSince: q.Get("pushed_since"),
		Sort:        q.Get("sort"),
		Page:        page,
	})
	if err != nil {
		s.writeGitHubError(w, "search_repositories", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetRepo(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), githubTimeout)
	defer cancel()
	res, err := s.github.GetRepository(ctx, r.PathValue("owner")+"/"+r.PathValue("repo"))
	if err != nil {
		s.writeGitHubError(w, "get_repository", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleGetIssue(w http.ResponseWriter, r *http.Request) {
	number, err := strconv.Atoi(r.PathValue("number"))
	if err != nil || number <= 0 {
		badParam(w, "Issue番号")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), githubTimeout)
	defer cancel()
	res, err := s.github.GetIssue(ctx, r.PathValue("owner")+"/"+r.PathValue("repo"), number)
	if err != nil {
		s.writeGitHubError(w, "get_issue", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
