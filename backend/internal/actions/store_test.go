package actions

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"amivoxdev/internal/github"
)

func issueDraft() Draft {
	return Draft{Kind: KindCreateIssue, Repo: "me/notes", Title: "調査メモ", Body: "本文"}
}

func commentDraft() Draft {
	return Draft{Kind: KindCreateComment, Repo: "tauri-apps/tauri", Number: 42, Body: "I'd like to work on this."}
}

func TestProposeAndTakeOnce(t *testing.T) {
	s := NewStore()
	a, err := s.Propose(issueDraft())
	if err != nil {
		t.Fatalf("Propose: %v", err)
	}
	if len(a.ID) != 32 {
		t.Errorf("ID = %q, want 32 hex characters", a.ID)
	}
	if a.ExpiresAt.Sub(a.CreatedAt) != TTL {
		t.Errorf("expiry = %v", a.ExpiresAt.Sub(a.CreatedAt))
	}

	got, err := s.Take(a.ID)
	if err != nil {
		t.Fatalf("Take: %v", err)
	}
	if got.Repo != "me/notes" || got.Title != "調査メモ" || got.Kind != KindCreateIssue {
		t.Errorf("action = %+v", got)
	}
	if _, err := s.Take(a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second Take: err = %v, want ErrNotFound", err)
	}
}

func TestIDsAreUnpredictableAndUnique(t *testing.T) {
	s := NewStore()
	seen := map[string]bool{}
	for i := 0; i < 15; i++ {
		a, err := s.Propose(commentDraft())
		if err != nil {
			t.Fatal(err)
		}
		if seen[a.ID] {
			t.Fatalf("duplicate ID %q", a.ID)
		}
		seen[a.ID] = true
	}
	if _, err := s.Take("0000000000000000"); !errors.Is(err, ErrNotFound) {
		t.Error("an unknown ID must not be found")
	}
	if _, err := s.Take(""); !errors.Is(err, ErrNotFound) {
		t.Error("an empty ID must not be found")
	}
}

func TestProposeValidates(t *testing.T) {
	s := NewStore()
	bad := map[string]Draft{
		"unknown kind":       {Kind: "delete_repo", Repo: "o/r", Body: "x"},
		"empty kind":         {Repo: "o/r", Title: "t", Body: "x"},
		"issue bad repo":     {Kind: KindCreateIssue, Repo: "nope", Title: "t"},
		"issue no title":     {Kind: KindCreateIssue, Repo: "o/r", Title: " "},
		"comment no number":  {Kind: KindCreateComment, Repo: "o/r", Body: "x"},
		"comment empty body": {Kind: KindCreateComment, Repo: "o/r", Number: 1, Body: ""},
	}
	for name, d := range bad {
		t.Run(name, func(t *testing.T) {
			_, err := s.Propose(d)
			if err == nil {
				t.Fatal("expected error")
			}
			var ge *github.Error
			if !errors.Is(err, ErrUnknownKind) && !errors.As(err, &ge) {
				t.Errorf("unexpected error type: %v", err)
			}
		})
	}
	if s.Len() != 0 {
		t.Errorf("invalid drafts were stored: %d", s.Len())
	}
}

func TestProposeNormalisesFieldsByKind(t *testing.T) {
	s := NewStore()
	d := issueDraft()
	d.Number = 99
	a, _ := s.Propose(d)
	if a.Number != 0 {
		t.Errorf("issue draft kept a number: %d", a.Number)
	}
	c := commentDraft()
	c.Title = "ignored"
	b, _ := s.Propose(c)
	if b.Title != "" {
		t.Errorf("comment draft kept a title: %q", b.Title)
	}
}

func TestExpiry(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewStore()
	s.now = func() time.Time { return now }

	a, _ := s.Propose(issueDraft())
	now = now.Add(TTL - time.Second)
	if s.Len() != 1 {
		t.Error("action expired early")
	}
	now = now.Add(time.Second)
	if _, err := s.Take(a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("expired action was taken: err = %v", err)
	}
	if s.Len() != 0 {
		t.Error("expired action not pruned")
	}
}

func TestCancel(t *testing.T) {
	s := NewStore()
	a, _ := s.Propose(commentDraft())
	if err := s.Cancel(a.ID); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if _, err := s.Take(a.ID); !errors.Is(err, ErrNotFound) {
		t.Error("cancelled action can still be taken")
	}
	if err := s.Cancel(a.ID); !errors.Is(err, ErrNotFound) {
		t.Error("cancelling twice must report not found")
	}
}

func TestCapacityEvictsOldest(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	s := NewStore()
	s.now = func() time.Time { return now }
	n := 0
	s.newID = func() (string, error) { n++; return fmt.Sprintf("id-%03d", n), nil }

	for i := 0; i < MaxPending+3; i++ {
		if _, err := s.Propose(issueDraft()); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}
	if s.Len() != MaxPending {
		t.Errorf("Len = %d, want %d", s.Len(), MaxPending)
	}
	if _, err := s.Take("id-001"); !errors.Is(err, ErrNotFound) {
		t.Error("oldest action should have been evicted")
	}
	if _, err := s.Take(fmt.Sprintf("id-%03d", MaxPending+3)); err != nil {
		t.Errorf("newest action missing: %v", err)
	}
}

func TestConcurrentTakeExecutesOnce(t *testing.T) {
	s := NewStore()
	a, _ := s.Propose(issueDraft())

	const goroutines = 50
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Take(a.ID); err == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Errorf("action was taken %d times, want exactly 1", wins)
	}
}
