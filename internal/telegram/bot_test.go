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
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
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
	dir := t.TempDir()
	t.Chdir(dir)
	deleted := make(chan string, 4)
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
		case "deleteMessage":
			deleted <- r.FormValue("message_id")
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
	b := &Bot{sources: music.NewSources(""), api: api, queue: make(chan job, 2), dir: dir, endpoint: srv.URL}
	b.search = func(_ context.Context, _ *youtube.Client, q string) ([]result, error) {
		if q != "песня" {
			t.Fatal(q)
		}
		return []result{{id, "Песня", "1:30"}, {"12345678901", "Другая", "1:20"}}, nil
	}
	b.source = func(_ context.Context, _ *youtube.Client, got string) (audio, error) {
		if got != id {
			t.Fatal(got)
		}
		return audio{"Песня", "Группа", 90, int64(len(payload)), strings.NewReader(payload)}, nil
	}
	m := &models.Message{ID: 5, Chat: models.Chat{ID: 42, Type: "private"}, From: &models.User{ID: 7}, Text: "песня"}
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
	if len(keyboard.InlineKeyboard) != 3 || keyboard.InlineKeyboard[2][0].CallbackData != "findAlbum" {
		t.Fatal(keyboard)
	}
	m.ReplyMarkup = &keyboard
	q := &models.CallbackQuery{ID: "1", Data: "track:00000000000", Message: models.MaybeInaccessibleMessage{Message: m}}
	b.handle(ctx, api, &models.Update{CallbackQuery: q})
	if len(b.queue) != 0 {
		t.Fatal("принят посторонний трек")
	}
	m.ID = 6
	m.Text = "Выберите трек\nпесня"
	q.Data = keyboard.InlineKeyboard[2][0].CallbackData
	b.handle(ctx, api, &models.Update{CallbackQuery: q})
	if len(b.queue) != 1 {
		t.Fatal("нет поиска альбома")
	}
	if j := <-b.queue; !j.findAlbum || j.query != "песня" {
		t.Fatal(j)
	}
	if len(deleted) != 1 || <-deleted != "6" {
		t.Fatal("не удалено меню поиска")
	}
	m.ID = 5
	q.Data = keyboard.InlineKeyboard[0][0].CallbackData
	b.queue <- job{}
	b.queue <- job{}
	b.handle(ctx, api, &models.Update{CallbackQuery: q})
	if len(deleted) != 0 {
		t.Fatal("меню удалено при заполненной очереди")
	}
	<-b.queue
	<-b.queue
	b.handle(ctx, api, &models.Update{CallbackQuery: q})
	b.handle(ctx, api, &models.Update{CallbackQuery: q})
	if len(b.queue) != 1 {
		t.Fatal("одно меню должно отправить один трек")
	}
	if len(deleted) != 1 || <-deleted != "5" {
		t.Fatal("меню не удалено")
	}
	j := <-b.queue
	if err := b.execute(ctx, j); err != nil {
		t.Fatal(err)
	}
	// Другой экземпляр бота с тем же каталогом во время ограничения YouTube.
	next := &Bot{sources: music.NewSources(""), api: api, dir: b.dir}
	pause(t, next.sources)
	if err := next.execute(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 2 || <-calls != "файл" || <-calls != "saved" {
		t.Fatal("повторная отправка не использовала file_id")
	}
}

func pause(t *testing.T, s *music.Sources) {
	t.Helper()
	if err := s.Do(t.Context(), time.Minute, func(context.Context, *youtube.Client) error { return youtube.ErrLimited }, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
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
	b := &Bot{sources: music.NewSources(""), api: api, dir: t.TempDir(), source: func(context.Context, *youtube.Client, string) (audio, error) {
		return audio{duration: 3600, size: maxSourceSize + 1}, nil
	}}
	j := job{chat: 1, id: "abcdefghijk"}
	if err := os.WriteFile(filepath.Join(b.dir, j.id+".id"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := b.send(t.Context(), j); !errors.Is(err, tooLarge) {
		t.Fatal(err)
	}
	pause(t, b.sources)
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
	m := &models.Message{Chat: models.Chat{ID: -12, Type: "supergroup"}, From: &models.User{ID: 1}, MessageThreadID: 15, IsTopicMessage: true}
	for _, s := range []string{"привет", "/search@OtherBot песня", "/search@musicbot название трека"} {
		m.Text = s
		b.handle(t.Context(), nil, &models.Update{Message: m})
	}
	if len(b.queue) != 1 || <-b.queue != (job{chat: -12, thread: 15, query: "название трека"}) {
		t.Fatal("неверный разбор команды в группе")
	}
	// Ответ на сообщение в группе без тем.
	m.IsTopicMessage = false
	b.handle(t.Context(), nil, &models.Update{Message: m})
	if j := <-b.queue; j.thread != 0 {
		t.Fatal("ответ на сообщение принят за тему")
	}
}

func TestSoundCloudDuringPause(t *testing.T) {
	replies := make(chan string, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replies <- r.FormValue("text") + " " + r.FormValue("reply_markup")
		fmt.Fprint(w, `{"ok":true,"result":{}}`)
	}))
	defer srv.Close()
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	b := &Bot{api: api, sources: music.NewSources(""), dir: t.TempDir()}
	calls := 0
	b.search = func(context.Context, *youtube.Client, string) ([]result, error) {
		calls++
		return nil, youtube.ErrLimited
	}
	v := music.Candidate{Title: "Запись", Duration: 90, URL: "https://soundcloud.com/test/track"}
	b.scSearch = func(_ context.Context, q string) (music.Candidate, error) {
		if q == "Песня" {
			return v, nil
		}
		return music.Candidate{}, youtube.ErrNotFound
	}
	for _, j := range []job{{chat: 1, query: "Песня"}, {chat: 1, id: "abcdefghijk", query: "Песня"}, {chat: 1, query: "Другая"}} {
		b.process(t.Context(), j)
		select {
		case reply := <-replies:
			if !strings.Contains(reply, "SoundCloud") || strings.Contains(reply, "track:"+soundID(v)) != (j.query == "Песня") {
				t.Fatal(reply)
			}
		default:
			t.Fatal("нет ответа")
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestInfoCommands(t *testing.T) {
	replies := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.FormValue("text"), "DURKLEYNmusic") {
			var options models.LinkPreviewOptions
			if err := json.Unmarshal([]byte(r.FormValue("link_preview_options")), &options); err != nil || options.IsDisabled == nil || !*options.IsDisabled || r.FormValue("parse_mode") != "HTML" {
				t.Error("для /about нужны HTML и отключённое превью")
			}
		} else if r.FormValue("parse_mode") != "" {
			t.Error("лишняя разметка в ответе")
		}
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
		{"/about", 8, -1, "group", `<a href="https://github.com/pifagor4ikh/DURKLEYNmusic">DURKLEYNmusic</a>`},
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
