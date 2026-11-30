package agent

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"
)

const (
	sessionTTL  = 2 * time.Hour
	maxSessions = 50
	// maxSessionBytes bounds the conversation sent to the model on each turn.
	maxSessionBytes = 200 << 10
)

// Session is one conversation. It lives in memory only.
type Session struct {
	ID string

	mu sync.Mutex
	// busy is true while a run is in progress.
	busy bool
	// items is the model input: user messages, model output items and tool
	// results, in order.
	items []json.RawMessage
	// turnStarts holds the index in items of each user message.
	turnStarts []int
	lastUsed   time.Time
}

// begin marks the session busy. It returns false if a run is in progress.
func (s *Session) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return false
	}
	s.busy = true
	return true
}

func (s *Session) end() {
	s.mu.Lock()
	s.busy = false
	s.mu.Unlock()
}

// trim drops the oldest whole turns until the conversation fits the budget.
// Whole turns are dropped so a tool call is never separated from its result.
func (s *Session) trim() {
	size := 0
	for _, it := range s.items {
		size += len(it)
	}
	for size > maxSessionBytes && len(s.turnStarts) > 1 {
		cut := s.turnStarts[1]
		for _, it := range s.items[:cut] {
			size -= len(it)
		}
		s.items = append([]json.RawMessage(nil), s.items[cut:]...)
		starts := make([]int, 0, len(s.turnStarts)-1)
		for _, idx := range s.turnStarts[1:] {
			starts = append(starts, idx-cut)
		}
		s.turnStarts = starts
	}
}

// SessionStore keeps conversations in memory.
type SessionStore struct {
	mu       sync.Mutex
	sessions map[string]*Session
	now      func() time.Time
}

// NewSessionStore creates an empty store.
func NewSessionStore() *SessionStore {
	return &SessionStore{sessions: make(map[string]*Session), now: time.Now}
}

// Get returns the session with the given ID, or a new one if the ID is empty,
// unknown or expired.
func (st *SessionStore) Get(id string) *Session {
	st.mu.Lock()
	defer st.mu.Unlock()
	now := st.now()

	for sid, s := range st.sessions {
		if now.Sub(s.lastUsed) > sessionTTL {
			delete(st.sessions, sid)
		}
	}
	if s, ok := st.sessions[id]; ok && id != "" {
		s.lastUsed = now
		return s
	}

	for len(st.sessions) >= maxSessions {
		var oldest *Session
		for _, s := range st.sessions {
			if oldest == nil || s.lastUsed.Before(oldest.lastUsed) {
				oldest = s
			}
		}
		delete(st.sessions, oldest.ID)
	}

	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic("agent: crypto/rand failed: " + err.Error())
	}
	s := &Session{ID: hex.EncodeToString(b), lastUsed: now}
	st.sessions[s.ID] = s
	return s
}

// Len returns the number of live sessions.
func (st *SessionStore) Len() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.sessions)
}
