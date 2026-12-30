package telegram

import (
	"context"
	"encoding/json"
	"errors"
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
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/info"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

func TestSearchResults(t *testing.T) {
	const video = `{"videoRenderer":{"videoId":"abcdefghijk","title":{"runs":[{"text":"А"},{"text":" Б"}]},"lengthText":{"simpleText":"2:30"}}}`
	const entries = video + "," + video + `,{"videoRenderer":{"videoId":"12345678901"}},{"videoRenderer":{"videoId":"../file","lengthText":{"simpleText":"1:00"}}}`
	const data = `{"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[{"itemSectionRenderer":{"contents":[` + entries + `]}}]}}}}}`
	for _, prefix := range []string{"<script>var ytInitialData = ", `<script type="application/json">`} {
		got, err := parseResults(strings.NewReader(prefix + data + "</script>"))
		if err != nil || len(got) != 1 || got[0] != (result{"abcdefghijk", "А Б", "2:30"}) {
			t.Fatalf("%+v, %v", got, err)
		}
	}
	if _, err := parseResults(strings.NewReader("<html></html>")); err == nil {
		t.Fatal("не распознана ошибка страницы")
	}
}

func TestSelectionAndResend(t *testing.T) {
	const id = "abcdefghijk"
	const payload = "тестовые байты"
	var keyboard models.InlineKeyboardMarkup
	buttons := make(chan models.InlineKeyboardMarkup, 1)
	calls := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 16); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		switch filepath.Base(r.URL.Path) {
		case "sendMessage":
			var markup models.InlineKeyboardMarkup
			if err := json.Unmarshal([]byte(r.FormValue("reply_markup")), &markup); err != nil {
				t.Error(err)
			}
			buttons <- markup
		case "answerCallbackQuery":
		case "sendAudio":
			if r.FormValue("audio") != "" {
				calls <- r.FormValue("audio")
			} else {
				f, h, err := r.FormFile("audio")
				if err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				defer f.Close()
				data, err := io.ReadAll(f)
				if err != nil || string(data) != payload || h.Filename != id+".m4a" || r.FormValue("title") != "Песня" || r.FormValue("performer") != "Группа" || r.FormValue("duration") != "90" || r.FormValue("chat_id") != "42" {
					t.Error("неверный файл или метаданные")
				}
				calls <- "файл"
			}
			fmt.Fprint(w, `{"ok":true,"result":{"audio":{"file_id":"saved"}}}`)
			return
		default:
			t.Error(r.URL.Path)
		}
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	}))
	defer srv.Close()
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	b := &Bot{api: api, queue: make(chan job, 2), dir: t.TempDir(), endpoint: srv.URL}
	b.search = func(_ context.Context, q string) ([]result, error) {
		if q != "песня" {
			t.Fatal(q)
		}
		return []result{{id, "Песня", "1:30"}, {"12345678901", "Другая", "1:20"}}, nil
	}
	b.source = func(_ context.Context, got string) (audio, error) {
		if got != id {
			t.Fatal(got)
		}
		return audio{"Песня", "Группа", 90, int64(len(payload)), strings.NewReader(payload)}, nil
	}
	m := &models.Message{Chat: models.Chat{ID: 42, Type: "private"}, From: &models.User{ID: 7}, Text: "песня"}
	ctx := t.Context()
	b.handle(ctx, api, &models.Update{Message: m})
	if len(b.queue) != 1 {
		t.Fatal("нет запроса")
	}
	if err := b.execute(ctx, <-b.queue); err != nil {
		t.Fatal(err)
	}
	select {
	case keyboard = <-buttons:
	default:
		t.Fatal("нет клавиатуры")
	}
	if len(keyboard.InlineKeyboard) != 2 {
		t.Fatal(keyboard)
	}
	m.ReplyMarkup = &keyboard
	q := &models.CallbackQuery{ID: "1", Data: "track:00000000000", Message: models.MaybeInaccessibleMessage{Message: m}}
	b.handle(ctx, api, &models.Update{CallbackQuery: q})
	if len(b.queue) != 0 {
		t.Fatal("принят посторонний трек")
	}
	q.Data = keyboard.InlineKeyboard[0][0].CallbackData
	b.handle(ctx, api, &models.Update{CallbackQuery: q})
	if len(b.queue) != 1 {
		t.Fatal("нет выбора")
	}
	j := <-b.queue
	if err := b.execute(ctx, j); err != nil {
		t.Fatal(err)
	}
	// Другой экземпляр бота с тем же каталогом во время ограничения YouTube.
	next := &Bot{api: api, dir: b.dir, pauseUntil: time.Now().Add(time.Minute)}
	if err := next.execute(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || <-calls != "файл" || <-calls != "saved" {
		t.Fatal("повторная отправка не использовала file_id")
	}
}

func TestExpiredFileID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: wrong file identifier"}`)
	}))
	defer srv.Close()
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	b := &Bot{api: api, dir: t.TempDir(), source: func(context.Context, string) (audio, error) { return audio{size: 51 << 20}, nil }}
	j := job{chat: 1, id: "abcdefghijk"}
	if err := os.WriteFile(filepath.Join(b.dir, j.id+".id"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.send(t.Context(), j); !errors.Is(err, tooLarge) {
		t.Fatal(err)
	}
	b.pauseUntil = time.Now().Add(time.Minute)
	if err := b.send(t.Context(), j); !errors.Is(err, youtube.ErrLimited) {
		t.Fatal(err)
	}
}

func TestMetadata(t *testing.T) {
	for _, tc := range []struct{ title, channel string }{{"Группа — Трек", "Канал"}, {"Трек", "Группа - Topic"}} {
		title, artist := metadata(tc.title, tc.channel)
		if title != "Трек" || artist != "Группа" {
			t.Fatal(title, artist)
		}
	}
}

func TestGroupSearch(t *testing.T) {
	b := &Bot{username: "MusicBot", queue: make(chan job, 3)}
	m := &models.Message{Chat: models.Chat{ID: -12, Type: "supergroup"}, From: &models.User{ID: 1}, MessageThreadID: 15}
	for _, s := range []string{"привет", "/search@OtherBot песня", "/search@musicbot название трека"} {
		m.Text = s
		b.handle(t.Context(), nil, &models.Update{Message: m})
	}
	if len(b.queue) != 1 || <-b.queue != (job{chat: -12, thread: 15, query: "название трека"}) {
		t.Fatal("неверный разбор команды в группе")
	}
}

func TestInfoCommands(t *testing.T) {
	replies := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replies <- r.FormValue("text")
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
	}))
	defer srv.Close()
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	b := &Bot{api: api, admin: 7, username: "MusicBot"}
	for _, tc := range []struct {
		cmd        string
		from, chat int64
		kind       models.ChatType
		want       string
	}{
		{"/status", 7, 7, "private", "ОЗУ процесса"},
		{"/status", 8, 8, "private", info.Denied},
		{"/status@MusicBot", 7, -1, "supergroup", "в личном чате"},
		{"/status", 7, 8, "private", "в личном чате"},
		{"/about", 8, -1, "group", info.About},
	} {
		m := &models.Message{Text: tc.cmd, From: &models.User{ID: tc.from}, Chat: models.Chat{ID: tc.chat, Type: tc.kind}}
		b.handle(t.Context(), api, &models.Update{Message: m})
		select {
		case got := <-replies:
			if !strings.Contains(got, tc.want) || strings.Contains(got, "ОЗУ") != (tc.want == "ОЗУ процесса") {
				t.Fatal(got)
			}
		default:
			t.Fatal("нет ответа на команду")
		}
	}
}
