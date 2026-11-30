package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// DefaultPerPage keeps result lists short enough to read aloud or scan.
	DefaultPerPage = 8
	MaxPerPage     = 20
	// maxKeywordRunes follows GitHub's 256-character limit for the free-text
	// part of a search query, with room to spare.
	maxKeywordRunes = 200
	// MaxBodyRunes caps issue and comment bodies handed to the UI and the LLM.
	MaxBodyRunes    = 6000
	maxCommentRunes = 1500
	excerptRunes    = 300
	// MaxComments is how many comments an issue detail includes.
	MaxComments = 10
)

var (
	ownerPattern    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	repoNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	languagePattern = regexp.MustCompile(`^[A-Za-z0-9+#. -]{1,40}$`)
	datePattern     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
)

// Issue is an issue as shown in lists.
type Issue struct {
	Repo      string   `json:"repo"`
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	State     string   `json:"state"`
	URL       string   `json:"url"`
	Labels    []string `json:"labels"`
	Author    string   `json:"author"`
	Comments  int      `json:"comments"`
	CreatedAt string   `json:"created_at"`
	UpdatedAt string   `json:"updated_at"`
	// Excerpt is the start of the body. Only search results carry it.
	Excerpt string `json:"excerpt,omitempty"`
}

// Comment is one issue comment.
type Comment struct {
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	URL       string `json:"url"`
}

// IssueDetail is an issue with its body and first comments.
type IssueDetail struct {
	Issue
	Body          string    `json:"body"`
	BodyTruncated bool      `json:"body_truncated"`
	CommentList   []Comment `json:"comment_list"`
}

// IssueSearchResult is one page of issue search results.
type IssueSearchResult struct {
	Query      string  `json:"query"`
	TotalCount int     `json:"total_count"`
	Items      []Issue `json:"items"`
}

// Repository is a repository summary.
type Repository struct {
	FullName      string   `json:"full_name"`
	Description   string   `json:"description"`
	URL           string   `json:"url"`
	Language      string   `json:"language"`
	Stars         int      `json:"stars"`
	Forks         int      `json:"forks"`
	OpenIssues    int      `json:"open_issues"`
	Topics        []string `json:"topics"`
	License       string   `json:"license"`
	DefaultBranch string   `json:"default_branch"`
	Archived      bool     `json:"archived"`
	HasIssues     bool     `json:"has_issues"`
	PushedAt      string   `json:"pushed_at"`
	UpdatedAt     string   `json:"updated_at"`
	ViewerCanPush bool     `json:"viewer_can_push"`
}

// RepoSearchResult is one page of repository search results.
type RepoSearchResult struct {
	Query      string       `json:"query"`
	TotalCount int          `json:"total_count"`
	Items      []Repository `json:"items"`
}

// IssueSearchParams are the supported issue search filters.
type IssueSearchParams struct {
	Keywords     string
	Repo         string // "owner/name"
	Language     string
	Labels       []string
	State        string // "open", "closed" or "" for both
	UpdatedSince string // YYYY-MM-DD
	MinComments  int
	Sort         string // "updated", "created", "comments" or "" for best match
	PerPage      int
	Page         int
}

// RepoSearchParams are the supported repository search filters.
type RepoSearchParams struct {
	Keywords    string
	Language    string
	MinStars    int
	PushedSince string // YYYY-MM-DD
	Sort        string // "stars", "updated" or "" for best match
	PerPage     int
	Page        int
}

// SplitRepo validates and splits "owner/name".
func SplitRepo(full string) (owner, name string, err error) {
	owner, name, ok := strings.Cut(strings.TrimSpace(full), "/")
	if !ok || !ownerPattern.MatchString(owner) || !repoNamePattern.MatchString(name) || name == "." || name == ".." {
		return "", "", invalid("リポジトリは owner/name の形式で指定してください。")
	}
	return owner, name, nil
}

// cleanKeywords removes characters that would change the meaning of a
// GitHub search query and bounds its length.
func cleanKeywords(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '"' || r < 0x20 {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxKeywordRunes {
		s = string([]rune(s)[:maxKeywordRunes])
	}
	return s
}

func quoteQualifier(v string) string {
	v = strings.TrimSpace(strings.ReplaceAll(v, `"`, ""))
	if strings.ContainsAny(v, " \t") {
		return `"` + v + `"`
	}
	return v
}

func validDate(s string) bool {
	if !datePattern.MatchString(s) {
		return false
	}
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

func pageParams(perPage, page int) (int, int) {
	if perPage <= 0 {
		perPage = DefaultPerPage
	}
	if perPage > MaxPerPage {
		perPage = MaxPerPage
	}
	if page <= 0 {
		page = 1
	}
	return perPage, page
}

// BuildIssueQuery turns the filters into a GitHub search query. It always
// restricts results to issues, since the search endpoint also returns pull
// requests.
func BuildIssueQuery(p IssueSearchParams) (string, error) {
	var parts []string
	if kw := cleanKeywords(p.Keywords); kw != "" {
		parts = append(parts, kw)
	}
	parts = append(parts, "is:issue")

	if p.Repo != "" {
		owner, name, err := SplitRepo(p.Repo)
		if err != nil {
			return "", err
		}
		parts = append(parts, "repo:"+owner+"/"+name)
	}
	if p.Language != "" {
		if !languagePattern.MatchString(p.Language) {
			return "", invalid("言語の指定が正しくありません。")
		}
		parts = append(parts, "language:"+quoteQualifier(p.Language))
	}
	if len(p.Labels) > 5 {
		return "", invalid("ラベルは5個まで指定できます。")
	}
	for _, l := range p.Labels {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if utf8.RuneCountInString(l) > 50 {
			return "", invalid("ラベル名が長すぎます。")
		}
		parts = append(parts, "label:"+quoteQualifier(l))
	}
	switch p.State {
	case "":
	case "open", "closed":
		parts = append(parts, "state:"+p.State)
	default:
		return "", invalid("state は open または closed を指定してください。")
	}
	if p.UpdatedSince != "" {
		if !validDate(p.UpdatedSince) {
			return "", invalid("更新日は YYYY-MM-DD の形式で指定してください。")
		}
		parts = append(parts, "updated:>="+p.UpdatedSince)
	}
	if p.MinComments < 0 {
		return "", invalid("コメント数は0以上で指定してください。")
	}
	if p.MinComments > 0 {
		parts = append(parts, "comments:>="+strconv.Itoa(p.MinComments))
	}
	if len(parts) == 1 {
		return "", invalid("検索条件を少なくとも1つ指定してください。")
	}
	return strings.Join(parts, " "), nil
}

// BuildRepoQuery turns the filters into a GitHub repository search query.
func BuildRepoQuery(p RepoSearchParams) (string, error) {
	var parts []string
	if kw := cleanKeywords(p.Keywords); kw != "" {
		parts = append(parts, kw)
	}
	if p.Language != "" {
		if !languagePattern.MatchString(p.Language) {
			return "", invalid("言語の指定が正しくありません。")
		}
		parts = append(parts, "language:"+quoteQualifier(p.Language))
	}
	if p.MinStars < 0 {
		return "", invalid("スター数は0以上で指定してください。")
	}
	if p.MinStars > 0 {
		parts = append(parts, "stars:>="+strconv.Itoa(p.MinStars))
	}
	if p.PushedSince != "" {
		if !validDate(p.PushedSince) {
			return "", invalid("更新日は YYYY-MM-DD の形式で指定してください。")
		}
		parts = append(parts, "pushed:>="+p.PushedSince)
	}
	if len(parts) == 0 {
		return "", invalid("検索条件を少なくとも1つ指定してください。")
	}
	return strings.Join(parts, " "), nil
}

type apiUser struct {
	Login string `json:"login"`
}

type apiIssue struct {
	Number        int       `json:"number"`
	Title         string    `json:"title"`
	State         string    `json:"state"`
	HTMLURL       string    `json:"html_url"`
	RepositoryURL string    `json:"repository_url"`
	Body          string    `json:"body"`
	User          *apiUser  `json:"user"`
	Comments      int       `json:"comments"`
	CreatedAt     string    `json:"created_at"`
	UpdatedAt     string    `json:"updated_at"`
	PullRequest   *struct{} `json:"pull_request"`
	Labels        []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (a apiIssue) toIssue(repo string) Issue {
	if repo == "" {
		// Search results carry ".../repos/{owner}/{name}".
		if _, after, ok := strings.Cut(a.RepositoryURL, "/repos/"); ok {
			repo = after
		}
	}
	labels := make([]string, 0, len(a.Labels))
	for _, l := range a.Labels {
		labels = append(labels, l.Name)
	}
	author := ""
	if a.User != nil {
		author = a.User.Login
	}
	return Issue{
		Repo: repo, Number: a.Number, Title: a.Title, State: a.State, URL: a.HTMLURL,
		Labels: labels, Author: author, Comments: a.Comments,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
	}
}

type apiRepo struct {
	FullName        string   `json:"full_name"`
	Description     string   `json:"description"`
	HTMLURL         string   `json:"html_url"`
	Language        string   `json:"language"`
	StargazersCount int      `json:"stargazers_count"`
	ForksCount      int      `json:"forks_count"`
	OpenIssuesCount int      `json:"open_issues_count"`
	Topics          []string `json:"topics"`
	DefaultBranch   string   `json:"default_branch"`
	Archived        bool     `json:"archived"`
	HasIssues       bool     `json:"has_issues"`
	PushedAt        string   `json:"pushed_at"`
	UpdatedAt       string   `json:"updated_at"`
	License         *struct {
		SPDXID string `json:"spdx_id"`
	} `json:"license"`
	Permissions *struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

func (a apiRepo) toRepository() Repository {
	r := Repository{
		FullName: a.FullName, Description: a.Description, URL: a.HTMLURL, Language: a.Language,
		Stars: a.StargazersCount, Forks: a.ForksCount, OpenIssues: a.OpenIssuesCount,
		Topics: a.Topics, DefaultBranch: a.DefaultBranch, Archived: a.Archived, HasIssues: a.HasIssues,
		PushedAt: a.PushedAt, UpdatedAt: a.UpdatedAt,
	}
	if r.Topics == nil {
		r.Topics = []string{}
	}
	if a.License != nil {
		r.License = a.License.SPDXID
	}
	if a.Permissions != nil {
		r.ViewerCanPush = a.Permissions.Push
	}
	return r
}

func truncateRunes(s string, max int) (string, bool) {
	if utf8.RuneCountInString(s) <= max {
		return s, false
	}
	return string([]rune(s)[:max]), true
}

// SearchIssues searches issues across GitHub.
func (c *Client) SearchIssues(ctx context.Context, p IssueSearchParams) (IssueSearchResult, error) {
	q, err := BuildIssueQuery(p)
	if err != nil {
		return IssueSearchResult{}, err
	}
	perPage, page := pageParams(p.PerPage, p.Page)
	query := url.Values{"q": {q}, "per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)}}
	switch p.Sort {
	case "":
	case "updated", "created", "comments":
		query.Set("sort", p.Sort)
		query.Set("order", "desc")
	default:
		return IssueSearchResult{}, invalid("sort は updated、created、comments のいずれかを指定してください。")
	}

	var resp struct {
		TotalCount int        `json:"total_count"`
		Items      []apiIssue `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/search/issues", query, nil, &resp); err != nil {
		return IssueSearchResult{}, err
	}
	out := IssueSearchResult{Query: q, TotalCount: resp.TotalCount, Items: make([]Issue, 0, len(resp.Items))}
	for _, it := range resp.Items {
		if it.PullRequest != nil {
			continue
		}
		issue := it.toIssue("")
		issue.Excerpt, _ = truncateRunes(strings.Join(strings.Fields(it.Body), " "), excerptRunes)
		out.Items = append(out.Items, issue)
	}
	return out, nil
}

// SearchRepositories searches repositories across GitHub.
func (c *Client) SearchRepositories(ctx context.Context, p RepoSearchParams) (RepoSearchResult, error) {
	q, err := BuildRepoQuery(p)
	if err != nil {
		return RepoSearchResult{}, err
	}
	perPage, page := pageParams(p.PerPage, p.Page)
	query := url.Values{"q": {q}, "per_page": {strconv.Itoa(perPage)}, "page": {strconv.Itoa(page)}}
	switch p.Sort {
	case "":
	case "stars", "updated":
		query.Set("sort", p.Sort)
		query.Set("order", "desc")
	default:
		return RepoSearchResult{}, invalid("sort は stars または updated を指定してください。")
	}

	var resp struct {
		TotalCount int       `json:"total_count"`
		Items      []apiRepo `json:"items"`
	}
	if err := c.do(ctx, http.MethodGet, "/search/repositories", query, nil, &resp); err != nil {
		return RepoSearchResult{}, err
	}
	out := RepoSearchResult{Query: q, TotalCount: resp.TotalCount, Items: make([]Repository, 0, len(resp.Items))}
	for _, it := range resp.Items {
		out.Items = append(out.Items, it.toRepository())
	}
	return out, nil
}

// GetRepository returns a repository summary.
func (c *Client) GetRepository(ctx context.Context, repo string) (Repository, error) {
	owner, name, err := SplitRepo(repo)
	if err != nil {
		return Repository{}, err
	}
	var resp apiRepo
	if err := c.do(ctx, http.MethodGet, "/repos/"+owner+"/"+name, nil, nil, &resp); err != nil {
		return Repository{}, err
	}
	return resp.toRepository(), nil
}

// GetIssue returns an issue with its body and first comments.
func (c *Client) GetIssue(ctx context.Context, repo string, number int) (IssueDetail, error) {
	owner, name, err := SplitRepo(repo)
	if err != nil {
		return IssueDetail{}, err
	}
	if number <= 0 {
		return IssueDetail{}, invalid("Issue番号は1以上で指定してください。")
	}
	base := fmt.Sprintf("/repos/%s/%s/issues/%d", owner, name, number)

	var ai apiIssue
	if err := c.do(ctx, http.MethodGet, base, nil, nil, &ai); err != nil {
		return IssueDetail{}, err
	}
	detail := IssueDetail{Issue: ai.toIssue(owner + "/" + name), CommentList: []Comment{}}
	detail.Body, detail.BodyTruncated = truncateRunes(ai.Body, MaxBodyRunes)

	if ai.Comments > 0 {
		var comments []struct {
			Body      string   `json:"body"`
			HTMLURL   string   `json:"html_url"`
			CreatedAt string   `json:"created_at"`
			User      *apiUser `json:"user"`
		}
		q := url.Values{"per_page": {strconv.Itoa(MaxComments)}}
		if err := c.do(ctx, http.MethodGet, base+"/comments", q, nil, &comments); err != nil {
			return IssueDetail{}, err
		}
		for _, cm := range comments {
			body, _ := truncateRunes(cm.Body, maxCommentRunes)
			author := ""
			if cm.User != nil {
				author = cm.User.Login
			}
			detail.CommentList = append(detail.CommentList, Comment{
				Author: author, Body: body, CreatedAt: cm.CreatedAt, URL: cm.HTMLURL,
			})
		}
	}
	return detail, nil
}
