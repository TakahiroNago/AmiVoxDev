// Package actions holds GitHub write operations that are waiting for the
// user's explicit approval.
//
// Nothing in this package writes to GitHub. A proposed action is only data
// until the confirmation endpoint, which is reachable from the confirmation
// UI and not from the AI, takes it out of the store and executes it.
package actions

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"amivoxdev/internal/github"
)

// Kind is the type of write operation.
type Kind string

const (
	KindCreateIssue   Kind = "create_issue"
	KindCreateComment Kind = "create_comment"
)

const (
	// TTL is how long a proposal stays valid without approval.
	TTL = 10 * time.Minute
	// MaxPending bounds the number of proposals kept in memory.
	MaxPending = 20
)

var (
	// ErrNotFound means the action does not exist, expired, was cancelled or
	// was already executed.
	ErrNotFound = errors.New("actions: not found")
	// ErrUnknownKind means the proposal names an unsupported operation.
	ErrUnknownKind = errors.New("actions: unknown kind")
)

// Draft is a write operation proposed by the AI or by the user.
type Draft struct {
	Kind   Kind   `json:"kind"`
	Repo   string `json:"repo"`
	Number int    `json:"number,omitempty"`
	Title  string `json:"title,omitempty"`
	Body   string `json:"body"`
}

// Action is a draft waiting for approval.
type Action struct {
	ID string `json:"id"`
	Draft
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Validate checks a draft without calling GitHub.
func (d Draft) Validate() error {
	switch d.Kind {
	case KindCreateIssue:
		return github.ValidateIssueInput(d.Repo, d.Title, d.Body)
	case KindCreateComment:
		return github.ValidateCommentInput(d.Repo, d.Number, d.Body)
	default:
		return ErrUnknownKind
	}
}

// Store keeps pending actions in memory.
type Store struct {
	mu      sync.Mutex
	pending map[string]Action
	now     func() time.Time
	newID   func() (string, error)
}

// NewStore creates an empty store.
func NewStore() *Store {
	return &Store{pending: make(map[string]Action), now: time.Now, newID: randomID}
}

func randomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Store) pruneLocked() {
	now := s.now()
	for id, a := range s.pending {
		if !now.Before(a.ExpiresAt) {
			delete(s.pending, id)
		}
	}
}

// Propose validates a draft and stores it for approval.
func (s *Store) Propose(d Draft) (Action, error) {
	if err := d.Validate(); err != nil {
		return Action{}, err
	}
	if d.Kind == KindCreateIssue {
		d.Number = 0
	} else {
		d.Title = ""
	}

	id, err := s.newID()
	if err != nil {
		return Action{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	// Drop the oldest proposals rather than refuse new ones.
	for len(s.pending) >= MaxPending {
		var oldestID string
		var oldest time.Time
		for pid, a := range s.pending {
			if oldestID == "" || a.CreatedAt.Before(oldest) {
				oldestID, oldest = pid, a.CreatedAt
			}
		}
		delete(s.pending, oldestID)
	}

	now := s.now()
	a := Action{ID: id, Draft: d, CreatedAt: now, ExpiresAt: now.Add(TTL)}
	s.pending[id] = a
	return a, nil
}

// Take removes and returns a pending action so it can be executed. Each
// action can be taken once: a second call, or a call after expiry or
// cancellation, returns ErrNotFound.
func (s *Store) Take(id string) (Action, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	a, ok := s.pending[id]
	if !ok {
		return Action{}, ErrNotFound
	}
	delete(s.pending, id)
	return a, nil
}

// Restore puts back an action that was taken but definitely not executed,
// so the user can try again. It keeps the original ID and expiry.
func (s *Store) Restore(a Action) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a.ID == "" || !s.now().Before(a.ExpiresAt) {
		return
	}
	s.pending[a.ID] = a
}

// Cancel discards a pending action.
func (s *Store) Cancel(id string) error {
	_, err := s.Take(id)
	return err
}

// Len returns the number of pending actions.
func (s *Store) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked()
	return len(s.pending)
}
