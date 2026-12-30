package music

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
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
	primary := func(_ context.Context, c *youtube.Client) error {
		calls++
		if c.Authenticated() != (calls == 2) {
			t.Fatalf("куки при вызове %d", calls)
		}
		return youtube.ErrLimited
	}
	miss := func(context.Context) error { return youtube.ErrNotFound }
	if err := s.Do(t.Context(), time.Minute, primary, func(context.Context) error { return nil }); err != nil || s.pending {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := s.Do(t.Context(), time.Minute, primary, miss); !youtube.IsLimited(err) || calls != i+1 {
			t.Fatal(i, err, calls)
		}
		s.until = time.Time{}
		if err := s.Do(t.Context(), time.Minute, primary, miss); !youtube.IsLimited(err) {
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

func TestWaitOutsideTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := NewSources("")
		hold := func(d time.Duration) {
			go s.Do(context.Background(), time.Hour, func(context.Context, *youtube.Client) error {
				time.Sleep(d)
				return nil
			}, nil)
			synctest.Wait()
		}
		run := func(ctx context.Context) error {
			return s.Do(ctx, 20*time.Second, func(ctx context.Context, _ *youtube.Client) error {
				time.Sleep(19 * time.Second)
				return ctx.Err()
			}, nil)
		}
		hold(time.Minute)
		if err := run(t.Context()); err != nil {
			t.Fatal("ожидание вошло в срок операции", err)
		}
		hold(waitTimeout + time.Second)
		if err := run(t.Context()); !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		hold(time.Minute)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := run(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
	})
}
