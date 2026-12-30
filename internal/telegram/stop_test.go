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

const (
	firstList  = "PL012345678910"
	secondList = "PL109876543210"
)

type sent struct{ method, text, markup string }

// В группе -5 администратор — 20, владелец — 30.
func stopBot(t *testing.T) (*Bot, chan sent) {
	t.Helper()
	t.Chdir(t.TempDir())
	calls := make(chan sent, 64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 16); err != nil {
			t.Error(err)
		}
		method := filepath.Base(r.URL.Path)
		switch method {
		case "getChatAdministrators":
			fmt.Fprint(w, `{"ok":true,"result":[{"status":"creator","user":{"id":30}},{"status":"administrator","user":{"id":20}}]}`)
			return
		case "answerCallbackQuery", "editMessageReplyMarkup":
			fmt.Fprint(w, `{"ok":true,"result":true}`)
		default:
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":9,"audio":{"file_id":"saved"}}}`)
		}
		calls <- sent{method, r.FormValue("text"), r.FormValue("reply_markup")}
	}))
	t.Cleanup(srv.Close)
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	return &Bot{api: api, dir: t.TempDir(), endpoint: srv.URL, sources: music.NewSources(""), queue: make(chan job, 4), albums: make(chan job, 4)}, calls
}

func (b *Bot) ask(t *testing.T, chat, user int64, list string) {
	t.Helper()
	m := &models.Message{Text: "/search https://www.youtube.com/playlist?list=" + list, Chat: models.Chat{ID: chat, Type: "supergroup"}, From: &models.User{ID: user}}
	b.handle(t.Context(), b.api, &models.Update{Message: m})
}

func waitFor(t *testing.T, calls chan sent, text string) sent {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case c := <-calls:
			if strings.Contains(c.text, text) {
				return c
			}
		case <-timeout:
			t.Fatalf("нет сообщения %q", text)
		}
	}
}

func TestStopPlaylist(t *testing.T) {
	b, calls := stopBot(t)
	b.playlist = func(_ context.Context, _ *youtube.Client, id string) ([]string, error) {
		if id == firstList {
			return []string{"abcdefghijk", "abcdefghij2", "abcdefghij3"}, nil
		}
		return []string{"abcdefghij4"}, nil
	}
	loads := make(chan string, 8)
	b.source = func(ctx context.Context, _ *youtube.Client, id string) (audio, error) {
		loads <- id
		if id == "abcdefghij4" {
			return audio{size: 1, data: strings.NewReader("x")}, nil
		}
		// Загрузка зависает на середине файла.
		r, w := io.Pipe()
		go func() {
			w.Write([]byte("x"))
			<-ctx.Done()
			w.CloseWithError(ctx.Err())
		}()
		return audio{size: 2, data: r}, nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); b.work(ctx) }()
	defer func() { cancel(); <-done }()

	b.ask(t, -5, 10, firstList)
	start := waitFor(t, calls, "Треков в плейлисте — 3")
	b.ask(t, 6, 10, secondList)
	waitFor(t, calls, "Перед ним — 1")
	var markup models.InlineKeyboardMarkup
	if err := json.Unmarshal([]byte(start.markup), &markup); err != nil {
		t.Fatal(err)
	}
	if id := <-loads; id != "abcdefghijk" {
		t.Fatal(id)
	}
	press := func(chat, user int64) {
		m := &models.Message{ID: 9, Chat: models.Chat{ID: chat, Type: "supergroup"}}
		q := &models.CallbackQuery{ID: "1", Data: markup.InlineKeyboard[0][0].CallbackData, From: models.User{ID: user}, Message: models.MaybeInaccessibleMessage{Message: m}}
		b.handle(t.Context(), b.api, &models.Update{CallbackQuery: q})
	}
	press(-5, 11)
	waitFor(t, calls, "автор запроса или администратор")
	press(6, 10)
	waitFor(t, calls, "уже завершён")
	if len(loads) != 0 {
		t.Fatal("остановил посторонний")
	}
	press(-5, 20)
	waitFor(t, calls, "Останавливаю")
	waitFor(t, calls, "Плейлист остановлен.\nОтправлено — 0")
	if files, _ := os.ReadDir(".tmp"); len(files) != 0 {
		t.Fatal("остались временные файлы", files)
	}
	waitFor(t, calls, "Треков в плейлисте — 1")
	waitFor(t, calls, "Отправлено — 1")
	if id := <-loads; id != "abcdefghij4" || len(loads) != 0 {
		t.Fatal("после остановки загружен трек", id)
	}
	press(-5, 10)
	waitFor(t, calls, "уже завершён")
}

func TestStopAccess(t *testing.T) {
	b, _ := stopBot(t)
	for _, tc := range []struct {
		user int64
		kind models.ChatType
		stop bool
	}{{10, "supergroup", true}, {20, "supergroup", true}, {30, "supergroup", true}, {11, "supergroup", false}, {11, "private", true}} {
		if msg := b.enqueueList(t.Context(), job{chat: -5, list: firstList}, 10); msg != "" {
			t.Fatal(msg)
		}
		r := (<-b.albums).run
		b.stopList(t.Context(), &models.CallbackQuery{Data: stopPrefix + r.token, From: models.User{ID: tc.user}, Message: models.MaybeInaccessibleMessage{Message: &models.Message{Chat: models.Chat{ID: -5, Type: tc.kind}}}})
		if stopped := r.ctx.Err() != nil; stopped != tc.stop {
			t.Fatal(tc)
		}
		b.forget(r)
	}
}

func TestRepeatedAndLongPlaylist(t *testing.T) {
	b, calls := stopBot(t)
	b.playlist = func(context.Context, *youtube.Client, string) ([]string, error) {
		return make([]string, maxPlaylist+50), nil
	}
	b.ask(t, -5, 10, firstList)
	b.ask(t, -5, 11, firstList)
	if c := <-calls; c.text != repeatedList || len(b.albums) != 1 {
		t.Fatal("принят повтор", c)
	}
	// В другом чате тот же плейлист разрешён.
	b.ask(t, -6, 10, firstList)
	if len(b.albums) != 2 {
		t.Fatal("плейлист другого чата отклонён")
	}
	a := b.openAlbum(t.Context(), <-b.albums)
	if a == nil || len(a.ids) != maxPlaylist {
		t.Fatal("не ограничена длина")
	}
	waitFor(t, calls, "Отправлю первые 100")
	b.forget(a.job.run)
	b.ask(t, -5, 11, firstList)
	if len(b.albums) != 2 {
		t.Fatal("завершённый плейлист нельзя запросить снова")
	}
}
