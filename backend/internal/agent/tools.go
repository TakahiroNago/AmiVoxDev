package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"amivoxdev/internal/actions"
	"amivoxdev/internal/github"
	"amivoxdev/internal/openai"
)

// Tool names. The model can call these and nothing else.
const (
	toolSearchIssues    = "search_github_issues"
	toolSearchRepos     = "search_github_repositories"
	toolGetIssue        = "get_github_issue"
	toolGetRepo         = "get_repository_info"
	toolSummarizeIssue  = "summarize_issue"
	toolAnalyzeIssue    = "analyze_issue"
	toolGenerateComment = "generate_issue_comment"
	toolCreateIssue     = "create_issue"
	toolPostComment     = "post_issue_comment"
	toolAttachSummaries = "attach_issue_summaries"
)

const (
	repoProp   = `"repo":{"type":"string","description":"リポジトリ。owner/name 形式（例: tauri-apps/tauri）"}`
	numberProp = `"number":{"type":"integer","description":"Issue番号"}`
)

func objectSchema(required string, props ...string) string {
	return `{"type":"object","properties":{` + strings.Join(props, ",") + `},"required":[` + required + `],"additionalProperties":false}`
}

// toolDefinitions is the complete list of tools offered to the model.
// Schemas use strict mode: every property is required and optional values
// are expressed as nullable.
var toolDefinitions = []openai.Tool{
	openai.FunctionTool(toolSearchIssues,
		"GitHubのIssueを検索する（読み取り専用）。条件は少なくとも1つ指定する。",
		objectSchema(`"keywords","repo","language","labels","state","updated_since","min_comments","sort"`,
			`"keywords":{"type":["string","null"],"description":"タイトルや本文に含まれる検索語。不要なら null"}`,
			`"repo":{"type":["string","null"],"description":"owner/name 形式のリポジトリ。全体から探すなら null"}`,
			`"language":{"type":["string","null"],"description":"リポジトリの主要言語（例: Rust）。不要なら null"}`,
			`"labels":{"type":"array","items":{"type":"string"},"description":"ラベル名（例: good first issue, help wanted, security）。不要なら空配列"}`,
			`"state":{"type":"string","enum":["open","closed","all"]}`,
			`"updated_since":{"type":["string","null"],"description":"この日以降に更新されたもの。YYYY-MM-DD。不要なら null"}`,
			`"min_comments":{"type":["integer","null"],"description":"コメント数の下限。不要なら null"}`,
			`"sort":{"type":"string","enum":["best_match","updated","created","comments"]}`,
		)),
	openai.FunctionTool(toolSearchRepos,
		"GitHubのリポジトリを検索する（読み取り専用）。リポジトリの owner/name を特定するときにも使う。",
		objectSchema(`"keywords","language","min_stars","pushed_since","sort"`,
			`"keywords":{"type":["string","null"],"description":"リポジトリ名や説明に含まれる検索語。不要なら null"}`,
			`"language":{"type":["string","null"],"description":"主要言語。不要なら null"}`,
			`"min_stars":{"type":["integer","null"],"description":"スター数の下限。不要なら null"}`,
			`"pushed_since":{"type":["string","null"],"description":"この日以降にPushされたもの。YYYY-MM-DD。不要なら null"}`,
			`"sort":{"type":"string","enum":["best_match","stars","updated"]}`,
		)),
	openai.FunctionTool(toolGetIssue,
		"指定したIssueの詳細（本文、ラベル、作成者、日時、コメント）を取得する（読み取り専用）。",
		objectSchema(`"repo","number"`, repoProp, numberProp)),
	openai.FunctionTool(toolGetRepo,
		"リポジトリの概要（説明、言語、スター数、Open Issue数、最終Push日など）を取得する（読み取り専用）。",
		objectSchema(`"repo"`, repoProp)),
	openai.FunctionTool(toolSummarizeIssue,
		"Issueの内容を整理・要約するための材料と構成を取得する。「説明して」「要約して」と言われたときに使う。",
		objectSchema(`"repo","number","audience"`, repoProp, numberProp,
			`"audience":{"type":"string","enum":["beginner","developer"],"description":"初心者向けの説明を求められたら beginner"}`)),
	openai.FunctionTool(toolAnalyzeIssue,
		"Issueを分析するための材料と構成を取得する。原因の仮説、難易度、調査手順、実装方針、テスト方針を求められたときに使う。",
		objectSchema(`"repo","number"`, repoProp, numberProp)),
	openai.FunctionTool(toolGenerateComment,
		"Issueに投稿するコメントの下書きを画面に表示する。投稿はしない。事前に get_github_issue などでIssueの内容を確認してから使う。",
		objectSchema(`"repo","number","comment_body"`, repoProp, numberProp,
			`"comment_body":{"type":"string","description":"コメントの本文（Markdown可）"}`)),
	openai.FunctionTool(toolCreateIssue,
		"Issue作成の提案を作り、ユーザーに確認画面を表示する。このツールはIssueを作成しない。作成はユーザーが確認画面で承認したときだけ行われる。",
		objectSchema(`"repo","title","body"`, repoProp,
			`"title":{"type":"string","description":"Issueのタイトル"}`,
			`"body":{"type":"string","description":"Issueの本文（Markdown可）"}`)),
	openai.FunctionTool(toolPostComment,
		"Issueへのコメント投稿の提案を作り、ユーザーに確認画面を表示する。このツールは投稿しない。投稿はユーザーが確認画面で承認したときだけ行われる。",
		objectSchema(`"repo","number","body"`, repoProp, numberProp,
			`"body":{"type":"string","description":"投稿するコメントの本文（Markdown可）"}`)),
	openai.FunctionTool(toolAttachSummaries,
		"検索結果のIssueカードに、AIによる一行要約を付ける。Issue検索のあとに一度呼ぶ。",
		objectSchema(`"summaries"`,
			`"summaries":{"type":"array","items":`+
				objectSchema(`"repo","number","summary"`, repoProp, numberProp,
					`"summary":{"type":"string","description":"日本語で40字程度の一行要約"}`)+`}`)),
}

// IssueSummary is a one-line AI summary for an issue card.
type IssueSummary struct {
	Repo    string `json:"repo"`
	Number  int    `json:"number"`
	Summary string `json:"summary"`
}

// CommentDraft is a comment the AI wrote but did not post.
type CommentDraft struct {
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Body   string `json:"body"`
}

// Event is sent to the UI while a run is in progress.
type Event struct {
	// Type is "session", "tool_start", "tool_result", "text_delta", "error"
	// or "done".
	Type      string `json:"type"`
	SessionID string `json:"session_id,omitempty"`
	Delta     string `json:"delta,omitempty"`
	Tool      string `json:"tool,omitempty"`
	// Label is a short Japanese description for the status line and history.
	Label string `json:"label,omitempty"`
	OK    *bool  `json:"ok,omitempty"`
	// Message is a Japanese error message.
	Message string `json:"message,omitempty"`

	Issues    []github.Issue      `json:"issues,omitempty"`
	Repos     []github.Repository `json:"repos,omitempty"`
	Summaries []IssueSummary      `json:"summaries,omitempty"`
	Draft     *CommentDraft       `json:"draft,omitempty"`
	// Action is a write waiting for the user's approval. Its ID goes to the
	// UI only and is never shown to the model.
	Action *actions.Action `json:"action,omitempty"`
}

// envelope is what the model sees as a tool result. External content is
// always nested under untrusted_data so the system prompt's rule about it
// applies to a clearly delimited part of the result.
type envelope struct {
	OK            bool   `json:"ok"`
	Error         string `json:"error,omitempty"`
	Note          string `json:"note,omitempty"`
	Guide         string `json:"guide,omitempty"`
	UntrustedData any    `json:"untrusted_data,omitempty"`
}

const maxToolOutputBytes = 80 << 10

func (e envelope) encode() string {
	b, err := json.Marshal(e)
	if err != nil || len(b) > maxToolOutputBytes {
		b, _ = json.Marshal(envelope{OK: false, Error: "ツールの結果が大きすぎるため返せませんでした。条件を絞ってください。"})
	}
	return string(b)
}

func boolPtr(b bool) *bool { return &b }

// runState tracks limits within a single run.
type runState struct {
	proposals int
}

// maxProposalsPerRun stops a confused or manipulated model from flooding the
// user with confirmation dialogs.
const maxProposalsPerRun = 2

func toolLabel(name string) string {
	switch name {
	case toolSearchIssues:
		return "Issue検索"
	case toolSearchRepos:
		return "リポジトリ検索"
	case toolGetIssue:
		return "Issue取得"
	case toolGetRepo:
		return "リポジトリ情報取得"
	case toolSummarizeIssue:
		return "Issue要約"
	case toolAnalyzeIssue:
		return "Issue分析"
	case toolGenerateComment:
		return "コメント案生成"
	case toolCreateIssue:
		return "Issue作成の提案"
	case toolPostComment:
		return "コメント投稿の提案"
	case toolAttachSummaries:
		return "要約の付与"
	default:
		return "不明なツール"
	}
}

func decodeArgs(raw string, v any) error {
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// failure builds the pair of results for a failed tool call.
func failure(name, label, message string) (string, Event) {
	return envelope{OK: false, Error: message}.encode(),
		Event{Type: "tool_result", Tool: name, Label: label, OK: boolPtr(false), Message: message}
}

func githubFailure(name, label string, err error) (string, Event) {
	var ge *github.Error
	if errors.As(err, &ge) {
		return failure(name, label, ge.UserMessage())
	}
	return failure(name, label, "GitHubの呼び出しに失敗しました。")
}

// execute runs one tool call. It returns the result for the model and the
// event for the UI. It never returns an error: failures are reported to the
// model as data so it can explain them to the user.
func (a *Agent) execute(ctx context.Context, call openai.FunctionCall, st *runState) (string, Event) {
	name := call.Name
	label := toolLabel(name)
	badArgs := func() (string, Event) {
		return failure(name, label, "ツールの引数が正しくありません。")
	}

	switch name {
	case toolSearchIssues:
		var in struct {
			Keywords     string   `json:"keywords"`
			Repo         string   `json:"repo"`
			Language     string   `json:"language"`
			Labels       []string `json:"labels"`
			State        string   `json:"state"`
			UpdatedSince string   `json:"updated_since"`
			MinComments  int      `json:"min_comments"`
			Sort         string   `json:"sort"`
		}
		if decodeArgs(call.Arguments, &in) != nil {
			return badArgs()
		}
		if in.State == "all" {
			in.State = ""
		}
		if in.Sort == "best_match" {
			in.Sort = ""
		}
		res, err := a.gh.SearchIssues(ctx, github.IssueSearchParams{
			Keywords: in.Keywords, Repo: in.Repo, Language: in.Language, Labels: in.Labels,
			State: in.State, UpdatedSince: in.UpdatedSince, MinComments: in.MinComments, Sort: in.Sort,
		})
		if err != nil {
			return githubFailure(name, label, err)
		}
		env := envelope{OK: true, UntrustedData: res}
		if len(res.Items) == 0 {
			env.Note = "該当するIssueは0件でした。条件を一度だけ緩めて再検索することを検討してください。"
		} else {
			env.Note = "結果は画面にカードで表示済みです。attach_issue_summaries で各Issueの一行要約を登録してください。"
		}
		return env.encode(), Event{
			Type: "tool_result", Tool: name, OK: boolPtr(true),
			Label:  fmt.Sprintf("%s: %s（%d件）", label, res.Query, res.TotalCount),
			Issues: nonNilIssues(res.Items),
		}

	case toolSearchRepos:
		var in struct {
			Keywords    string `json:"keywords"`
			Language    string `json:"language"`
			MinStars    int    `json:"min_stars"`
			PushedSince string `json:"pushed_since"`
			Sort        string `json:"sort"`
		}
		if decodeArgs(call.Arguments, &in) != nil {
			return badArgs()
		}
		if in.Sort == "best_match" {
			in.Sort = ""
		}
		res, err := a.gh.SearchRepositories(ctx, github.RepoSearchParams{
			Keywords: in.Keywords, Language: in.Language, MinStars: in.MinStars, PushedSince: in.PushedSince, Sort: in.Sort,
		})
		if err != nil {
			return githubFailure(name, label, err)
		}
		return envelope{OK: true, UntrustedData: res}.encode(), Event{
			Type: "tool_result", Tool: name, OK: boolPtr(true),
			Label: fmt.Sprintf("%s: %s（%d件）", label, res.Query, res.TotalCount),
			Repos: res.Items,
		}

	case toolGetRepo:
		var in struct {
			Repo string `json:"repo"`
		}
		if decodeArgs(call.Arguments, &in) != nil {
			return badArgs()
		}
		repo, err := a.gh.GetRepository(ctx, in.Repo)
		if err != nil {
			return githubFailure(name, label, err)
		}
		return envelope{OK: true, UntrustedData: repo}.encode(), Event{
			Type: "tool_result", Tool: name, OK: boolPtr(true),
			Label: label + ": " + repo.FullName, Repos: []github.Repository{repo},
		}

	case toolGetIssue, toolSummarizeIssue, toolAnalyzeIssue:
		var in struct {
			Repo     string `json:"repo"`
			Number   int    `json:"number"`
			Audience string `json:"audience"`
		}
		if decodeArgs(call.Arguments, &in) != nil {
			return badArgs()
		}
		detail, err := a.gh.GetIssue(ctx, in.Repo, in.Number)
		if err != nil {
			return githubFailure(name, label, err)
		}
		env := envelope{OK: true, UntrustedData: detail}
		switch name {
		case toolSummarizeIssue:
			env.Guide = summarizeGuide
			if in.Audience == "beginner" {
				env.Guide += "\n" + beginnerNote
			}
		case toolAnalyzeIssue:
			env.Guide = analyzeGuide
		}
		return env.encode(), Event{
			Type: "tool_result", Tool: name, OK: boolPtr(true),
			Label:  fmt.Sprintf("%s: %s#%d", label, detail.Repo, detail.Number),
			Issues: []github.Issue{detail.Issue},
		}

	case toolGenerateComment:
		var in struct {
			Repo        string `json:"repo"`
			Number      int    `json:"number"`
			CommentBody string `json:"comment_body"`
		}
		if decodeArgs(call.Arguments, &in) != nil {
			return badArgs()
		}
		if err := github.ValidateCommentInput(in.Repo, in.Number, in.CommentBody); err != nil {
			return githubFailure(name, label, err)
		}
		return envelope{OK: true, Note: "下書きを画面に表示しました。まだ投稿されていません。投稿するにはユーザーが下書きの「投稿する」ボタンを押すか、投稿を依頼する必要があります。"}.encode(),
			Event{
				Type: "tool_result", Tool: name, OK: boolPtr(true),
				Label: fmt.Sprintf("%s: %s#%d", label, in.Repo, in.Number),
				Draft: &CommentDraft{Repo: in.Repo, Number: in.Number, Body: in.CommentBody},
			}

	case toolCreateIssue:
		var in struct {
			Repo  string `json:"repo"`
			Title string `json:"title"`
			Body  string `json:"body"`
		}
		if decodeArgs(call.Arguments, &in) != nil {
			return badArgs()
		}
		return a.propose(name, label, st, actions.Draft{
			Kind: actions.KindCreateIssue, Repo: in.Repo, Title: in.Title, Body: in.Body,
		})

	case toolPostComment:
		var in struct {
			Repo   string `json:"repo"`
			Number int    `json:"number"`
			Body   string `json:"body"`
		}
		if decodeArgs(call.Arguments, &in) != nil {
			return badArgs()
		}
		return a.propose(name, label, st, actions.Draft{
			Kind: actions.KindCreateComment, Repo: in.Repo, Number: in.Number, Body: in.Body,
		})

	case toolAttachSummaries:
		var in struct {
			Summaries []IssueSummary `json:"summaries"`
		}
		if decodeArgs(call.Arguments, &in) != nil {
			return badArgs()
		}
		clean := make([]IssueSummary, 0, len(in.Summaries))
		for _, s := range in.Summaries {
			if _, _, err := github.SplitRepo(s.Repo); err != nil || s.Number <= 0 {
				continue
			}
			s.Summary = strings.TrimSpace(s.Summary)
			if utf8.RuneCountInString(s.Summary) > 200 {
				s.Summary = string([]rune(s.Summary)[:200])
			}
			if s.Summary != "" && len(clean) < github.MaxPerPage {
				clean = append(clean, s)
			}
		}
		return envelope{OK: true, Note: "要約をカードに表示しました。"}.encode(),
			Event{Type: "tool_result", Tool: name, OK: boolPtr(true), Label: label, Summaries: clean}

	default:
		return failure(name, label, "そのツールは存在しません。定義されたツールだけを使ってください。")
	}
}

// propose registers a write for the user's approval. It does not write.
func (a *Agent) propose(name, label string, st *runState, d actions.Draft) (string, Event) {
	if st.proposals >= maxProposalsPerRun {
		return failure(name, label, "1回の依頼で作成できる書き込みの提案は"+fmt.Sprint(maxProposalsPerRun)+"件までです。")
	}
	action, err := a.actions.Propose(d)
	if err != nil {
		if errors.Is(err, actions.ErrUnknownKind) {
			return failure(name, label, "対応していない操作です。")
		}
		return githubFailure(name, label, err)
	}
	st.proposals++

	target := d.Repo
	if d.Kind == actions.KindCreateComment {
		target = fmt.Sprintf("%s#%d", d.Repo, d.Number)
	}
	// The model is told only that approval is pending. It never sees the ID.
	return envelope{OK: true, Note: "確認待ちの提案を作成し、ユーザーに確認画面を表示しました。まだGitHubには書き込まれていません。ユーザーが確認画面で実行ボタンを押すまで実行されません。"}.encode(),
		Event{Type: "tool_result", Tool: name, OK: boolPtr(true), Label: label + ": " + target, Action: &action}
}

func nonNilIssues(items []github.Issue) []github.Issue {
	if items == nil {
		return []github.Issue{}
	}
	return items
}
