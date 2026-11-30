// Package agent runs the tool-calling loop that connects the user's request,
// the language model and GitHub.
//
// The model never calls GitHub itself. It can only ask for one of the tools
// defined in this package, and the backend decides how each is carried out.
// Tools that would write to GitHub only register a proposal; execution
// happens elsewhere, after the user approves it in the UI.
package agent

import (
	"context"
	"errors"
	"log/slog"
	"time"
	"unicode/utf8"

	"amivoxdev/internal/actions"
	"amivoxdev/internal/github"
	"amivoxdev/internal/openai"
)

const (
	// maxIterations bounds model turns per request, and with it cost.
	maxIterations = 6
	// maxToolCallsPerRun bounds GitHub calls per request.
	maxToolCallsPerRun = 12
	// MaxMessageRunes bounds the user's message.
	MaxMessageRunes = 2000
)

var (
	// ErrBusy means the session is already processing a request.
	ErrBusy = errors.New("agent: session is busy")
	// ErrTooManySteps means the model kept calling tools without answering.
	ErrTooManySteps = errors.New("agent: too many steps")
	// ErrInvalidMessage means the user's message was empty or too long.
	ErrInvalidMessage = errors.New("agent: invalid message")
)

// LLM is the language model.
type LLM interface {
	Respond(ctx context.Context, r openai.Request, onDelta func(string)) (openai.Result, error)
}

// GitHubReader is the read-only part of GitHub available to tools. Write
// methods are deliberately absent: the agent cannot write even by mistake.
type GitHubReader interface {
	SearchIssues(ctx context.Context, p github.IssueSearchParams) (github.IssueSearchResult, error)
	SearchRepositories(ctx context.Context, p github.RepoSearchParams) (github.RepoSearchResult, error)
	GetRepository(ctx context.Context, repo string) (github.Repository, error)
	GetIssue(ctx context.Context, repo string, number int) (github.IssueDetail, error)
}

// Proposer registers a write for the user's approval.
type Proposer interface {
	Propose(d actions.Draft) (actions.Action, error)
}

// Agent runs conversations.
type Agent struct {
	llm     LLM
	gh      GitHubReader
	actions Proposer
	log     *slog.Logger
	now     func() time.Time
}

// New creates an agent.
func New(llm LLM, gh GitHubReader, proposer Proposer, log *slog.Logger) *Agent {
	return &Agent{llm: llm, gh: gh, actions: proposer, log: log, now: time.Now}
}

// Run processes one user message in the session and reports progress through
// emit. On failure the session is left as it was before the call, so a retry
// starts clean.
func (a *Agent) Run(ctx context.Context, sess *Session, text string, emit func(Event)) error {
	if text == "" || utf8.RuneCountInString(text) > MaxMessageRunes {
		return ErrInvalidMessage
	}
	if !sess.begin() {
		return ErrBusy
	}
	defer sess.end()

	snapshotItems, snapshotTurns := len(sess.items), len(sess.turnStarts)
	committed := false
	defer func() {
		if !committed {
			sess.items = sess.items[:snapshotItems]
			sess.turnStarts = sess.turnStarts[:snapshotTurns]
		}
	}()

	sess.turnStarts = append(sess.turnStarts, len(sess.items))
	sess.items = append(sess.items, openai.UserMessage(text))

	state := &runState{}
	toolCalls := 0
	wroteText := false
	start := a.now()
	var usage openai.Usage

	for i := 0; i < maxIterations; i++ {
		firstDelta := true
		res, err := a.llm.Respond(ctx, openai.Request{
			Instructions: systemPrompt(a.now()),
			Input:        sess.items,
			Tools:        toolDefinitions,
		}, func(delta string) {
			// Separate text written before and after tool calls.
			if firstDelta && wroteText {
				delta = "\n\n" + delta
			}
			firstDelta = false
			wroteText = true
			emit(Event{Type: "text_delta", Delta: delta})
		})
		if err != nil {
			return err
		}
		usage.InputTokens += res.Usage.InputTokens
		usage.OutputTokens += res.Usage.OutputTokens
		sess.items = append(sess.items, res.Output...)

		if len(res.Calls) == 0 {
			committed = true
			sess.trim()
			// Only counts and timings are logged, never conversation content.
			a.log.Info("agent run ok",
				"iterations", i+1, "tool_calls", toolCalls,
				"input_tokens", usage.InputTokens, "output_tokens", usage.OutputTokens,
				"elapsed_ms", a.now().Sub(start).Milliseconds())
			return nil
		}

		for _, call := range res.Calls {
			toolCalls++
			var output string
			var ev Event
			if toolCalls > maxToolCallsPerRun {
				output, ev = failure(call.Name, toolLabel(call.Name), "1回の依頼で使えるツール呼び出しの上限に達しました。ここまでの結果で回答してください。")
			} else {
				emit(Event{Type: "tool_start", Tool: call.Name, Label: toolLabel(call.Name)})
				output, ev = a.execute(ctx, call, state)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			emit(ev)
			sess.items = append(sess.items, openai.FunctionOutput(call.CallID, output))
		}
	}
	return ErrTooManySteps
}
