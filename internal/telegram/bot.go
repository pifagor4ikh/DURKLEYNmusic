// Package telegram принимает запросы и отправляет выбранные треки.
package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/info"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type job struct {
	chat      int64
	thread    int
	query, id string
}

type Bot struct {
	admin         info.Admin
	api           *tg.Bot
	username      string
	queue         chan job
	search        func(context.Context, string) ([]result, error)
	source        func(context.Context, string) (audio, error)
	endpoint, dir string
	pauseUntil    time.Time
}

func New(token string, client *youtube.Client, admin info.Admin) (*Bot, error) {
	b := &Bot{
		admin:    admin,
		queue:    make(chan job, 12),
		search:   search,
		source:   func(ctx context.Context, id string) (audio, error) { return openAudio(ctx, client, id) },
		endpoint: "https://api.telegram.org",
	}
	api, err := tg.New(token,
		tg.WithSkipGetMe(),
		tg.WithDefaultHandler(b.handle),
		tg.WithNotAsyncHandlers(),
		tg.WithUpdatesChannelCap(32),
		tg.WithAllowedUpdates(tg.AllowedUpdates{"message", "callback_query"}),
		tg.WithErrorsHandler(func(error) { slog.Warn("ошибка получения обновлений Telegram") }),
	)
	if err != nil {
		return nil, errors.New("проверьте TELEGRAM_TOKEN")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	me, err := api.GetMe(ctx)
	if err != nil {
		return nil, errors.New("не удалось подключиться к Telegram, проверьте TELEGRAM_TOKEN и сеть")
	}
	b.api = api
	b.username = me.Username
	b.dir = filepath.Join("data", "telegram", fmt.Sprint(api.ID()))
	if err := os.MkdirAll(b.dir, 0700); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *Bot) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case j := <-b.queue:
				b.process(ctx, j)
			}
		}
	}()
	b.api.Start(ctx)
	cancel()
	<-done
}

func (b *Bot) handle(ctx context.Context, api *tg.Bot, u *models.Update) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if q := u.CallbackQuery; q != nil {
		m := q.Message.Message
		answer := "Кнопка недоступна."
		id, ok := strings.CutPrefix(q.Data, "track:")
		if ok && videoID.MatchString(id) && m != nil && hasButton(m, q.Data) {
			select {
			case b.queue <- job{chat: m.Chat.ID, thread: m.MessageThreadID, id: id}:
				answer = "Отправлю трек."
			default:
				answer = busy
			}
		}
		_, _ = api.AnswerCallbackQuery(ctx, &tg.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: answer})
		return
	}
	m := u.Message
	if m == nil || m.Text == "" || m.From == nil || m.From.IsBot {
		return
	}
	j := job{chat: m.Chat.ID, thread: m.MessageThreadID, query: strings.TrimSpace(m.Text)}
	if strings.HasPrefix(j.query, "/") {
		cmd, arg, _ := strings.Cut(j.query, " ")
		cmd, name, addressed := strings.Cut(cmd, "@")
		if addressed && !strings.EqualFold(name, b.username) {
			return
		}
		switch cmd {
		case "/about":
			b.reply(ctx, j, info.About, nil)
			return
		case "/status":
			if m.Chat.Type != "private" || m.Chat.ID != m.From.ID {
				b.reply(ctx, j, "Статистика доступна администратору в личном чате с ботом.", nil)
				return
			}
			b.reply(ctx, j, b.admin.Status(uint64(m.From.ID)), nil)
			return
		case "/start", "/help":
			j.query = ""
		case "/search":
			j.query = strings.TrimSpace(arg)
		default:
			return
		}
	} else if m.Chat.Type != "private" {
		return
	}
	if j.query == "" || len([]rune(j.query)) > 200 {
		b.reply(ctx, j, "Введите /search и название трека (до 200 символов). В личном чате можно просто написать название.\n/about — репозиторий и авторы.\n/status — статистика для администратора.", nil)
		return
	}
	select {
	case b.queue <- j:
	default:
		b.reply(ctx, j, busy, nil)
	}
}

const busy = "Очередь заполнена. Попробуйте позже."

func hasButton(m *models.Message, data string) bool {
	if m.ReplyMarkup == nil {
		return false
	}
	for _, row := range m.ReplyMarkup.InlineKeyboard {
		for _, button := range row {
			if button.CallbackData == data {
				return true
			}
		}
	}
	return false
}

func (b *Bot) reply(ctx context.Context, j job, text string, keyboard *models.InlineKeyboardMarkup) {
	params := &tg.SendMessageParams{ChatID: j.chat, MessageThreadID: j.thread, Text: text}
	if keyboard != nil {
		params.ReplyMarkup = keyboard
	}
	if _, err := b.api.SendMessage(ctx, params); err != nil && ctx.Err() == nil {
		slog.Warn("не удалось отправить сообщение в Telegram")
	}
}

func (b *Bot) process(parent context.Context, j job) {
	timeout := 20 * time.Second
	if j.id != "" {
		timeout = 5 * time.Minute
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	err := b.execute(ctx, j)
	if err == nil || parent.Err() != nil {
		return
	}
	msg := "Не удалось отправить трек. Попробуйте другой результат."
	switch {
	case youtube.IsLimited(err):
		if !b.paused() {
			b.pauseUntil = time.Now().Add(time.Minute)
		}
		msg = "YouTube ограничил запросы. Попробуйте через минуту."
	case j.id == "":
		msg = "Поиск временно недоступен. Попробуйте позже."
	case errors.Is(err, tooLarge):
		msg = "Трек слишком большой для Telegram."
	case errors.Is(err, youtube.ErrNoAudio), errors.Is(err, youtube.ErrLive):
		msg = "У трека нет готовой дорожки M4A. Выберите другой результат."
	}
	replyCtx, stop := context.WithTimeout(parent, 8*time.Second)
	defer stop()
	b.reply(replyCtx, j, msg, nil)
}

func (b *Bot) paused() bool { return time.Now().Before(b.pauseUntil) }

func (b *Bot) execute(ctx context.Context, j job) error {
	if j.id != "" {
		return b.send(ctx, j)
	}
	if b.paused() {
		return youtube.ErrLimited
	}
	results, err := b.search(ctx, j.query)
	if err != nil {
		return err
	}
	if len(results) == 0 {
		b.reply(ctx, j, "Треки не найдены. Уточните название.", nil)
		return nil
	}
	keyboard := &models.InlineKeyboardMarkup{}
	for _, r := range results {
		button := models.InlineKeyboardButton{Text: r.Duration + " · " + r.Title, CallbackData: "track:" + r.ID}
		keyboard.InlineKeyboard = append(keyboard.InlineKeyboard, []models.InlineKeyboardButton{button})
	}
	b.reply(ctx, j, "Выберите трек", keyboard)
	return nil
}
