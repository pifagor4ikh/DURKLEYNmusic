package music

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func library(t *testing.T, limit int64) *Library {
	t.Helper()
	l, err := New(t.TempDir(), limit, NewSources(""))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func fake(_ context.Context, q string, _ bool, _ int, f *boundedFile) (metadata, error) {
	if err := f.reset(); err != nil {
		return metadata{}, err
	}
	_, err := io.Copy(f, strings.NewReader(q))
	return metadata{Title: q, Duration: time.Minute}, err
}

func TestQueue(t *testing.T) {
	l := library(t, 1<<20)
	var calls, active atomic.Int32
	l.fetch = func(ctx context.Context, q string, b bool, n int, f *boundedFile) (metadata, error) {
		if active.Add(1) != 1 {
			t.Error("параллельная загрузка")
		}
		defer active.Add(-1)
		calls.Add(1)
		time.Sleep(10 * time.Millisecond)
		return fake(ctx, q, b, n, f)
	}
	var wg sync.WaitGroup
	for _, q := range []string{"один", "два", "один", "два"} {
		wg.Go(func() {
			track, err := l.Track(t.Context(), q, 64000)
			if err != nil {
				t.Error(err)
				return
			}
			defer track.Close()
			data, err := io.ReadAll(track)
			if err != nil || string(data) != q || track.Title != q {
				t.Error(string(data), err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}

func TestCancelledWait(t *testing.T) {
	l := library(t, 1<<20)
	l.slot <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := l.Track(ctx, "трек", 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestCacheLimit(t *testing.T) {
	l := library(t, headerSize+3)
	l.fetch = fake
	for _, q := range []string{"abc", "def"} {
		track, err := l.Track(t.Context(), q, 0)
		if err != nil {
			t.Fatal(err)
		}
		track.Close()
	}
	if _, err := l.Track(t.Context(), "abcd", 0); !errors.Is(err, errSize) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(l.dir)
	if err != nil || len(entries) != 1 {
		t.Fatal(entries, err)
	}
	reopened, err := New(l.dir, l.limit, NewSources(""))
	if err != nil {
		t.Fatal(err)
	}
	reopened.fetch = nil
	track, err := reopened.Track(t.Context(), " DEF ", 0)
	if err != nil {
		t.Fatal(err)
	}
	track.Close()
}

func TestRejectShortAudio(t *testing.T) {
	l := library(t, 1<<20)
	l.fetch = func(ctx context.Context, _ string, _ bool, _ int, f *boundedFile) (metadata, error) {
		if err := f.reset(); err != nil {
			return metadata{}, err
		}
		if _, err := f.Write([]byte{0xa3, 0x86, 0x81, 0, 0, 0x80, 0xfc, 1}); err != nil {
			return metadata{}, err
		}
		return f.check(ctx, "запись", 3*time.Minute)
	}
	if _, err := l.Track(t.Context(), "запись", 0); err == nil {
		t.Fatal("принят отрывок")
	}
	if entries, err := os.ReadDir(l.dir); err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
}
