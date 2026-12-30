package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

func TestPlaylistFiles(t *testing.T) {
	t.Run("ссылка", func(t *testing.T) { checkPlaylistFiles(t, false) })
	t.Run("название", func(t *testing.T) { checkPlaylistFiles(t, true) })
}

func checkPlaylistFiles(t *testing.T, byName bool) {
	t.Chdir(t.TempDir())
	const list = "OLAK5uy_0123456789"
	buttons := make(chan string, 1)
	const first = "abcdefghijk"
	const last = "12345678901"
	calls := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 16); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		if r.FormValue("chat_id") != "-77" || r.FormValue("message_thread_id") != "42" {
			t.Error("потерян чат или тема")
		}
		switch filepath.Base(r.URL.Path) {
		case "sendMessage":
			if keyboard := r.FormValue("reply_markup"); keyboard != "" && !strings.Contains(keyboard, stopPrefix) {
				buttons <- keyboard
			} else {
				calls <- r.FormValue("text")
			}
			fmt.Fprint(w, `{"ok":true,"result":{}}`)
		case "sendAudio":
			id := r.FormValue("audio")
			if id == "" {
				file, h, err := r.FormFile("audio")
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				defer file.Close()
				data, err := io.ReadAll(file)
				id = string(data)
				if err != nil || h.Filename != id+".m4a" || r.FormValue("title") != id {
					t.Error("неверное содержимое файла")
				}
			}
			calls <- id
			fmt.Fprintf(w, `{"ok":true,"result":{"audio":{"file_id":"saved-%s"}}}`, id)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	b := &Bot{api: api, dir: t.TempDir(), endpoint: srv.URL, sources: music.NewSources(""), albums: make(chan job, 1), queue: make(chan job, 1)}
	b.playlist = func(_ context.Context, _ *youtube.Client, id string) ([]string, error) {
		if id != list {
			t.Fatal(id)
		}
		return []string{first, "large000000", "unavailable", last, first}, nil
	}
	b.source = func(_ context.Context, _ *youtube.Client, id string) (audio, error) {
		switch id {
		case "large000000":
			return audio{duration: 3600, size: maxSourceSize + 1}, nil
		case "unavailable":
			return audio{}, youtube.ErrNoAudio
		}
		return audio{id, "Группа", 90, int64(len(id)), strings.NewReader(id)}, nil
	}
	m := &models.Message{Text: "/search https://music.youtube.com/playlist?list=" + list, Chat: models.Chat{ID: -77, Type: "supergroup"}, MessageThreadID: 42, IsTopicMessage: true, From: &models.User{ID: 11}}
	ctx := t.Context()
	if byName {
		m.Text = "/album Группа Пластинка"
		b.albumSearch = func(_ context.Context, _ *youtube.Client, q string) ([]youtube.Album, error) {
			if q != "Группа Пластинка" {
				t.Fatal(q)
			}
			return []youtube.Album{{ID: list, Title: "Пластинка", Details: "Группа • 2020"}}, nil
		}
	}
	b.handle(ctx, api, &models.Update{Message: m})
	if byName {
		if len(b.queue) != 1 {
			t.Fatal("нет запроса альбома")
		}
		if err := b.execute(ctx, <-b.queue); err != nil {
			t.Fatal(err)
		}
		if len(buttons) != 1 {
			t.Fatal("нет кнопок")
		}
		if err := json.Unmarshal([]byte(<-buttons), &m.ReplyMarkup); err != nil {
			t.Fatal(err)
		}
		button := m.ReplyMarkup.InlineKeyboard[0][0]
		if button.Text != "Пластинка · Группа • 2020" || button.CallbackData != "album:"+list {
			t.Fatal(button)
		}
		q := &models.CallbackQuery{Data: "album:OLAK5uy_1234567890", From: *m.From, Message: models.MaybeInaccessibleMessage{Message: m}}
		b.selectButton(ctx, q)
		if len(b.albums) != 0 {
			t.Fatal("принят посторонний альбом")
		}
		q.Data = button.CallbackData
		b.selectButton(ctx, q)
	}
	if len(b.albums) != 1 || len(b.queue) != 0 {
		t.Fatal("плейлист попал в обычный поиск")
	}
	a := b.openAlbum(ctx, <-b.albums)
	if a == nil {
		t.Fatal("не открыт плейлист")
	}
	for range 5 {
		a.step(ctx, b)
	}
	a.finish(ctx, b)
	if len(a.ids) != 0 || a.sent != 3 || a.skipped != 1 || a.large != 1 || len(calls) != 5 {
		t.Fatal(a, len(calls))
	}
	for _, want := range []string{"плейлисте", first, last, "saved-" + first, "Отправлено — 3"} {
		if got := <-calls; !strings.Contains(got, want) {
			t.Fatalf("получено %q, ожидалось %q", got, want)
		}
	}
}

func TestPlaylistBackoff(t *testing.T) {
	b := &Bot{dir: t.TempDir(), sources: music.NewSources("")}
	pause(t, b.sources)
	a := &album{job: job{chat: 1, list: "PL012345678910"}, ids: []string{"abcdefghijk", "12345678901"}}
	if delay := a.step(t.Context(), b); delay < time.Minute || len(a.ids) != 2 || a.sent != 0 {
		t.Fatal(delay, a)
	}
	a.step(t.Context(), b)
	if len(a.ids) != 0 || a.skipped != 2 {
		t.Fatal(a)
	}
}

func TestAlbumTelegramPause(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		fmt.Fprint(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":17}}`)
	}))
	defer srv.Close()
	b := &Bot{dir: t.TempDir(), sources: music.NewSources(""), endpoint: srv.URL}
	api, err := tg.New("123:test", tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	b.api = api
	b.source = func(context.Context, *youtube.Client, string) (audio, error) {
		return audio{size: 1, data: strings.NewReader("x")}, nil
	}
	a := &album{job: job{chat: 1, list: "PL012345678910"}, ids: []string{"abcdefghijk"}}
	if delay := a.step(t.Context(), b); delay != 17*time.Second || len(a.ids) != 1 {
		t.Fatal(delay, a)
	}
}

func TestPrivatePlaylist(t *testing.T) {
	b := &Bot{albums: make(chan job, 1), queue: make(chan job, 1)}
	m := &models.Message{Text: "https://youtube.com/watch?v=abcdefghijk&list=PL123456789012&si=" + strings.Repeat("a", 220), Chat: models.Chat{ID: 5, Type: "private"}, From: &models.User{ID: 5}}
	b.handle(t.Context(), nil, &models.Update{Message: m})
	if len(b.albums) != 1 || (<-b.albums).list != "PL123456789012" {
		t.Fatal("ссылка в личном чате не распознана")
	}
}

func TestCachedPartsResumePerAlbum(t *testing.T) {
	calls := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 16); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		calls <- r.FormValue("audio")
		if len(calls) == 2 {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":17}}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
	}))
	defer srv.Close()
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	b := &Bot{api: api, dir: t.TempDir()}
	const id = "abcdefghijk"
	if err := os.WriteFile(filepath.Join(b.dir, id+".id"), []byte("1\n2"), 0600); err != nil {
		t.Fatal(err)
	}
	a := album{job: job{chat: 1, list: "PL012345678910"}, ids: []string{id}}
	other := album{job: a.job, ids: []string{id}}
	if delay := a.step(t.Context(), b); delay != 17*time.Second || a.sent != 0 {
		t.Fatal(delay, a)
	}
	other.step(t.Context(), b)
	a.step(t.Context(), b)
	if a.sent != 1 || other.sent != 1 || len(calls) != 5 {
		t.Fatal(a, other, len(calls))
	}
	for _, want := range []string{"1", "2", "1", "2", "2"} {
		if got := <-calls; got != want {
			t.Fatal(got, want)
		}
	}
}
