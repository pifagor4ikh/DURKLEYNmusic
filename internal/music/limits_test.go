package music

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

func TestUserLimits(t *testing.T) {
	var l UserLimits
	now := time.Now()
	for i := range 10 {
		if !l.allow(1, now.Add(time.Duration(i)*time.Second)) {
			t.Fatal(i)
		}
	}
	if l.allow(1, now.Add(59*time.Second)) || !l.allow(2, now.Add(59*time.Second)) {
		t.Fatal("лимит на пользователя")
	}
	if !l.allow(1, now.Add(time.Minute)) || l.allow(1, now.Add(time.Minute)) {
		t.Fatal("граница минуты")
	}
	l.allow(3, now.Add(2*time.Minute))
	if len(l.users) != 1 {
		t.Fatal("не удалены старые записи")
	}
}

func TestSharedPause(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.txt")
	if err := os.WriteFile(path, []byte(".youtube.com\tTRUE\t/\tTRUE\t0\ttest\tvalue\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := NewSources(path)
	var calls int
	primary := func(c *youtube.Client) error {
		calls++
		if c.Authenticated() != (calls == 2) {
			t.Fatalf("куки при вызове %d", calls)
		}
		return youtube.ErrLimited
	}
	miss := func() error { return youtube.ErrNotFound }
	if err := s.Do(t.Context(), primary, func() error { return nil }); err != nil || s.pending {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := s.Do(t.Context(), primary, miss); !youtube.IsLimited(err) || calls != i+1 {
			t.Fatal(i, err, calls)
		}
		s.until = time.Time{}
		if err := s.Do(t.Context(), primary, miss); !youtube.IsLimited(err) {
			t.Fatal(err)
		}
	}
}

func TestPausedLink(t *testing.T) {
	s := NewSources("")
	s.until = time.Now().Add(time.Minute)
	_, err := s.fetch(t.Context(), "https://youtu.be/abcdefghijk", true, 64000, nil)
	if !youtube.IsLimited(err) || s.pending {
		t.Fatal(err)
	}
}
