package httpapi

import (
	"context"
	"errors"
	"net/http"

	"amivoxdev/internal/actions"
	"amivoxdev/internal/github"
)

// handleProposeAction registers a write the user started from the UI, such
// as posting a comment draft. Like AI proposals, it writes nothing: it only
// creates the entry that the confirmation dialog then asks about.
func (s *Server) handleProposeAction(w http.ResponseWriter, r *http.Request) {
	var draft actions.Draft
	if !readJSON(w, r, &draft) {
		return
	}
	action, err := s.actions.Propose(draft)
	if err != nil {
		if errors.Is(err, actions.ErrUnknownKind) {
			writeError(w, http.StatusBadRequest, "unknown_action", "対応していない操作です。")
			return
		}
		s.writeGitHubError(w, "propose_action", err)
		return
	}
	writeJSON(w, http.StatusCreated, action)
}

type confirmRequest struct {
	// Confirm must be true. It makes approval an explicit statement in the
	// request rather than a side effect of calling the URL.
	Confirm bool `json:"confirm"`
	// Title and Body carry edits the user made in the confirmation dialog.
	// The target repository and issue cannot be changed here.
	Title *string `json:"title"`
	Body  *string `json:"body"`
}

type confirmResponse struct {
	Kind   actions.Kind `json:"kind"`
	Repo   string       `json:"repo"`
	Number int          `json:"number"`
	URL    string       `json:"url"`
}

// handleConfirmAction is the only code path that writes to GitHub. It runs
// when the user presses the execute button in the confirmation dialog. The
// AI has no tool that reaches it and never learns the action ID.
func (s *Server) handleConfirmAction(w http.ResponseWriter, r *http.Request) {
	var req confirmRequest
	if !readJSON(w, r, &req) {
		return
	}
	if !req.Confirm {
		writeError(w, http.StatusBadRequest, "confirmation_required", "実行には明示的な承認が必要です。")
		return
	}

	action, err := s.actions.Take(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "action_not_found",
			"この操作は見つかりません。有効期限切れ、キャンセル済み、または実行済みの可能性があります。")
		return
	}

	draft := action.Draft
	if req.Title != nil && draft.Kind == actions.KindCreateIssue {
		draft.Title = *req.Title
	}
	if req.Body != nil {
		draft.Body = *req.Body
	}
	if err := draft.Validate(); err != nil {
		s.actions.Restore(action)
		s.writeGitHubError(w, "confirm_action", err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), githubTimeout)
	defer cancel()

	var created github.Created
	switch draft.Kind {
	case actions.KindCreateIssue:
		created, err = s.github.CreateIssue(ctx, draft.Repo, draft.Title, draft.Body)
	case actions.KindCreateComment:
		created, err = s.github.CreateComment(ctx, draft.Repo, draft.Number, draft.Body)
	}
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		if definitelyNotWritten(err) {
			// Keep the proposal so the user can fix the cause and retry.
			s.actions.Restore(action)
			s.writeGitHubError(w, "confirm_"+string(draft.Kind), err)
			return
		}
		s.log.Warn("github write outcome unknown", "kind", string(draft.Kind))
		writeError(w, http.StatusBadGateway, "github_write_unknown",
			"GitHubからの応答を確認できませんでした。書き込みが完了している可能性があるため、GitHub上で確認してからやり直してください。")
		return
	}

	// The target is logged for the audit trail; the content is not.
	s.log.Info("github write executed", "kind", string(draft.Kind), "repo", created.Repo, "number", created.Number)
	writeJSON(w, http.StatusOK, confirmResponse{Kind: draft.Kind, Repo: created.Repo, Number: created.Number, URL: created.URL})
}

// definitelyNotWritten reports whether a failed write certainly did not
// reach GitHub. After a timeout or a dropped connection the write may have
// succeeded, so those are not retried automatically, to avoid duplicates.
func definitelyNotWritten(err error) bool {
	var ge *github.Error
	if !errors.As(err, &ge) {
		return false
	}
	switch ge.Kind {
	case github.KindInvalidInput, github.KindNoToken, github.KindUnauthorized, github.KindForbidden,
		github.KindNotFound, github.KindGone, github.KindValidation, github.KindRateLimited:
		return true
	}
	return false
}

func (s *Server) handleCancelAction(w http.ResponseWriter, r *http.Request) {
	// Cancelling something already gone is still a success for the caller.
	_ = s.actions.Cancel(r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}
