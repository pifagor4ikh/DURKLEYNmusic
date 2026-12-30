package telegram

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

// Первые limit запросов каждого метода получают ответ 429.
func retryBot(t *testing.T, limit int) (*Bot, chan string) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	calls := make(chan string, 16)
	seen := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 16); err != nil {
			t.Error(err)
		}
		method := filepath.Base(r.URL.Path)
		chat := r.FormValue("chat_id")
		seen[method+chat]++
		calls <- method + " " + chat + " " + r.FormValue("text")
		if chat == "1" && seen[method+chat] <= limit {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":1}}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{"audio":{"file_id":"saved"}}}`)
	}))
	t.Cleanup(srv.Close)
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	return &Bot{api: api, dir: dir, endpoint: srv.URL, sources: music.NewSources(""), queue: make(chan job, 4), albums: make(chan job, 1)}, calls
}

func next(t *testing.T, calls chan string) string {
	t.Helper()
	select {
	case s := <-calls:
		return s
	case <-time.After(5 * time.Second):
		t.Fatal("нет запроса к Telegram")
		return ""
	}
}

func TestRetryTrack(t *testing.T) {
	b, calls := retryBot(t, 1)
	loads := map[string]int{}
	b.source = func(_ context.Context, _ *youtube.Client, id string) (audio, error) {
		loads[id]++
		return audio{"Песня", "Группа", 90, 1, strings.NewReader("x")}, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { b.work(ctx); close(done) }()
	b.queue <- job{chat: 1, id: "abcdefghijk"}
	b.queue <- job{chat: 2, id: "12345678901"}
	// Второй чат не ждёт паузу первого.
	for _, want := range []string{"sendAudio 1 ", "sendAudio 2 ", "sendAudio 1 "} {
		if got := next(t, calls); got != want {
			t.Fatalf("получено %q, нужно %q", got, want)
		}
	}
	cancel()
	<-done
	if loads["abcdefghijk"] != 1 {
		t.Fatal("трек загружен повторно")
	}
	if files, err := os.ReadDir(".tmp"); err != nil || len(files) != 0 {
		t.Fatal("остались временные файлы", err)
	}
}

func TestRetryMenu(t *testing.T) {
	b, calls := retryBot(t, 1)
	searches := 0
	b.search = func(context.Context, *youtube.Client, string) ([]result, error) {
		searches++
		return []result{{"abcdefghijk", "Песня", "1:30"}}, nil
	}
	r := b.process(t.Context(), job{chat: 1, query: "песня"})
	if r == nil {
		t.Fatal("меню не будет отправлено повторно")
	}
	if r = b.process(t.Context(), r.job); r != nil || searches != 1 || len(calls) != 2 {
		t.Fatal(r, searches, len(calls))
	}
}

func TestRetryOnce(t *testing.T) {
	b, calls := retryBot(t, 2)
	b.source = func(context.Context, *youtube.Client, string) (audio, error) {
		return audio{size: 1, data: strings.NewReader("x")}, nil
	}
	r := b.process(t.Context(), job{chat: 1, id: "abcdefghijk"})
	if r == nil {
		t.Fatal("нет повторной отправки")
	}
	r = b.process(t.Context(), r.job)
	next(t, calls)
	next(t, calls)
	// Уведомление ждёт паузу, иначе Telegram отклонит и его.
	if r == nil || len(calls) != 0 {
		t.Fatal("уведомление не отложено")
	}
	if b.process(t.Context(), r.job) == nil {
		// sendMessage тоже дважды получает 429 и больше не повторяется.
		next(t, calls)
	} else {
		t.Fatal("уведомление повторяется")
	}
	if b.process(t.Context(), r.job) != nil {
		t.Fatal("уведомление повторяется")
	}
	next(t, calls)
	b.process(t.Context(), r.job)
	if got := next(t, calls); !strings.Contains(got, "Telegram ограничил") {
		t.Fatal(got)
	}
	if files, _ := os.ReadDir(".tmp"); len(files) != 0 {
		t.Fatal("остались временные файлы")
	}
}

func TestDelayedFilesDoNotBlockQueue(t *testing.T) {
	b, calls := retryBot(t, 100)
	b.queue = make(chan job, 12)
	b.source = func(context.Context, *youtube.Client, string) (audio, error) {
		return audio{size: 1, data: strings.NewReader("x")}, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	for range maxDelayed + 2 {
		b.queue <- job{chat: 1, id: "abcdefghijk"}
	}
	b.queue <- job{chat: 2, id: "12345678901"}
	done := make(chan struct{})
	go func() { b.work(ctx); close(done) }()
	for next(t, calls) != "sendAudio 2 " {
	}
	if files, err := os.ReadDir(".tmp"); err != nil || len(files) > maxDelayed+1 {
		t.Fatal("лишние временные файлы", len(files), err)
	}
	cancel()
	<-done
	if files, _ := os.ReadDir(".tmp"); len(files) != 0 {
		t.Fatal("остались временные файлы")
	}
}

func TestCleanTemp(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, name := range []string{tempPrefix + "1", "ready"} {
		if err := os.MkdirAll(filepath.Join(".tmp", name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := cleanTemp(); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(".tmp"); err != nil || len(files) != 1 || files[0].Name() != "ready" {
		t.Fatal(files, err)
	}
}

func TestUploadFreesSources(t *testing.T) {
	b, calls := retryBot(t, 0)
	b.source = func(context.Context, *youtube.Client, string) (audio, error) {
		return audio{size: 1, data: strings.NewReader("x")}, nil
	}
	free := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		free <- b.sources.Do(ctx, time.Second, func(context.Context, *youtube.Client) error { return nil }, nil)
		fmt.Fprint(w, `{"ok":true,"result":{"audio":{"file_id":"saved"}}}`)
	}))
	defer srv.Close()
	b.endpoint = srv.URL
	if r := b.process(t.Context(), job{chat: 2, id: "abcdefghijk"}); r != nil || len(calls) != 0 {
		t.Fatal(r, len(calls))
	}
	if err := <-free; err != nil {
		t.Fatal("отправка держит очередь загрузок", err)
	}
}
