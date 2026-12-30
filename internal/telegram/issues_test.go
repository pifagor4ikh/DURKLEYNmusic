package telegram

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

func TestCommandOnNewLine(t *testing.T) {
	b := &Bot{username: "MusicBot", queue: make(chan job, 4)}
	m := &models.Message{Chat: models.Chat{ID: -12, Type: "supergroup"}, From: &models.User{ID: 1}}
	for _, text := range []string{"/search\nназвание трека", "/search@MusicBot\nназвание трека", "/search\t название трека"} {
		m.Text = text
		b.handle(t.Context(), nil, &models.Update{Message: m})
		if len(b.queue) != 1 || <-b.queue != (job{chat: -12, query: "название трека"}) {
			t.Fatalf("не разобрано %q", text)
		}
	}
	m.Text = "/album\nназвание"
	b.handle(t.Context(), nil, &models.Update{Message: m})
	if len(b.queue) != 1 || <-b.queue != (job{chat: -12, query: "название", findAlbum: true}) {
		t.Fatal("не разобран поиск альбома")
	}
}

func TestAnonymousAdmin(t *testing.T) {
	b := &Bot{queue: make(chan job, 16)}
	chat := models.Chat{ID: -12, Type: "supergroup"}
	bot := &models.User{ID: 1087968824, IsBot: true}
	m := &models.Message{Text: "/search песня", Chat: chat, From: bot}
	b.handle(t.Context(), nil, &models.Update{Message: m})
	if len(b.queue) != 0 {
		t.Fatal("принято сообщение бота")
	}
	m.SenderChat = &chat
	for range 10 {
		b.handle(t.Context(), nil, &models.Update{Message: m})
	}
	if len(b.queue) != 10 {
		t.Fatal("не принято сообщение анонимного администратора")
	}
	// Лимит одной группы не должен мешать другой.
	other := models.Chat{ID: -13, Type: "supergroup"}
	m.Chat, m.SenderChat = other, &other
	b.handle(t.Context(), nil, &models.Update{Message: m})
	if len(b.queue) != 11 {
		t.Fatal("лимит считается не по чату")
	}
}

func TestMixLink(t *testing.T) {
	b, calls := retryBot(t, 0)
	m := &models.Message{Chat: models.Chat{ID: 5, Type: "private"}, From: &models.User{ID: 5}}
	const video = "dQw4w9WgXcQ"
	for _, text := range []string{
		"https://www.youtube.com/watch?v=" + video + "&list=RD" + video + "&start_radio=1",
		"/album https://youtu.be/" + video + "?list=RDMM",
	} {
		m.Text = text
		b.handle(t.Context(), b.api, &models.Update{Message: m})
		if len(b.albums) != 0 || len(b.queue) != 1 || <-b.queue != (job{chat: 5, id: video}) {
			t.Fatalf("микс не заменён видео: %q", text)
		}
	}
	m.Text = "https://www.youtube.com/playlist?list=RD" + video
	b.handle(t.Context(), b.api, &models.Update{Message: m})
	if len(b.albums) != 0 || len(b.queue) != 0 || !strings.Contains(next(t, calls), "Миксы YouTube не поддерживаются") {
		t.Fatal("нет объяснения про микс")
	}
	m.Text = "https://music.youtube.com/playlist?list=RDCLAK5uy_0123456789"
	b.handle(t.Context(), b.api, &models.Update{Message: m})
	if len(b.albums) != 1 {
		t.Fatal("подборка YouTube Music принята за микс")
	}
}

func TestBlockedChat(t *testing.T) {
	for _, tc := range []struct {
		code    int
		reason  string
		blocked bool
	}{
		{400, "Bad Request: not enough rights to send music to the chat", true},
		{400, "Bad Request: TOPIC_CLOSED", true},
		{400, "Bad Request: chat not found", true},
		{403, "Forbidden: bot was kicked from the supergroup chat", true},
		{400, "Bad Request: failed to get HTTP URL content", false},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			t.Chdir(t.TempDir())
			texts := make(chan string, 4)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseMultipartForm(1 << 16); err != nil {
					t.Error(err)
				}
				if filepath.Base(r.URL.Path) == "sendMessage" {
					texts <- r.FormValue("text")
					fmt.Fprint(w, `{"ok":true,"result":{}}`)
					return
				}
				w.WriteHeader(tc.code)
				fmt.Fprintf(w, `{"ok":false,"error_code":%d,"description":%q}`, tc.code, tc.reason)
			}))
			defer srv.Close()
			api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
			if err != nil {
				t.Fatal(err)
			}
			loads := 0
			b := &Bot{api: api, dir: t.TempDir(), endpoint: srv.URL, sources: music.NewSources("")}
			b.source = func(context.Context, *youtube.Client, string) (audio, error) {
				loads++
				return audio{size: 1, data: strings.NewReader("x")}, nil
			}
			a := &album{job: job{chat: -1, list: "PL012345678910"}}
			a.ctx, a.cancel = context.WithCancel(t.Context())
			for i := range 10 {
				a.ids = append(a.ids, fmt.Sprintf("abcdefghij%d", i))
			}
			for len(a.ids) > 0 {
				a.step(t.Context(), b)
			}
			a.finish(t.Context(), b)
			want := 10
			if tc.blocked {
				want = 1
			}
			if loads != want || a.skipped != 10 {
				t.Fatal(loads, a.skipped)
			}
			const message = "не может отправлять музыку"
			if got := <-texts; strings.Contains(got, message) != tc.blocked {
				t.Fatal(got)
			}
			b.process(t.Context(), job{chat: -1, id: "abcdefghijk"})
			if got := <-texts; strings.Contains(got, message) != tc.blocked {
				t.Fatal(got)
			}
		})
	}
}
