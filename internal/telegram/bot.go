// Package telegram принимает запросы и отправляет выбранные треки.
package telegram

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/commands"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/info"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/release"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type job struct {
	delivery  *delivery
	chat      int64
	thread    int
	query, id string
	list      string
}

type Bot struct {
	admin         info.Admin
	api           *tg.Bot
	username      string
	queue         chan job
	albums        chan job
	playlist      func(context.Context, *youtube.Client, string) ([]string, error)
	search        func(context.Context, *youtube.Client, string) ([]result, error)
	source        func(context.Context, *youtube.Client, string) (audio, error)
	endpoint, dir string
	sources       *music.Sources
	limits        music.UserLimits
	scSearch      func(context.Context, string) (music.Candidate, error)
	recent        [128]music.Candidate
	next          int
}

func New(token string, sources *music.Sources, admin info.Admin) (*Bot, error) {
	b := &Bot{
		admin:    admin,
		queue:    make(chan job, 12),
		albums:   make(chan job, 12),
		playlist: func(ctx context.Context, c *youtube.Client, id string) ([]string, error) { return c.Playlist(ctx, id) },
		search:   search,
		source:   openAudio,
		sources:  sources,
		scSearch: music.SearchSoundCloud,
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
		b.work(ctx)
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
		if ok && (videoID.MatchString(id) || scID.MatchString(id)) && m != nil {
			if title := buttonTitle(m, q.Data); title != "" {
				if !b.limits.Allow(uint64(q.From.ID)) {
					answer = music.UserLimitMessage
				} else {
					answer = enqueue(b.queue, job{chat: m.Chat.ID, thread: m.MessageThreadID, id: id, query: title})
					if answer == "" {
						answer = "Отправлю трек."
					}
				}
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

		command, ok := commands.Lookup(commands.Telegram, strings.TrimPrefix(cmd, "/"))
		if !ok {
			return
		}
		if command.Private && (m.Chat.Type != "private" || m.Chat.ID != m.From.ID) {
			b.reply(ctx, j, "Статистика доступна администратору в личном чате с ботом.", nil)
			return
		}
		if text, shared := command.Reply(commands.Telegram, b.admin, uint64(m.From.ID)); shared {
			params := &tg.SendMessageParams{Text: text}
			if command.Links {
				params.ParseMode = models.ParseModeHTML
				params.LinkPreviewOptions = &models.LinkPreviewOptions{IsDisabled: tg.True()}
			}
			b.message(ctx, j, params)
			return
		}
		if command.Name != commands.Search {
			return
		}
		j.query = strings.TrimSpace(arg)
	} else if m.Chat.Type != "private" {
		return
	}
	queue := b.queue
	if id, ok := youtube.PlaylistID(j.query); ok {
		j.list = id
		j.query = ""
		queue = b.albums
	} else if j.query == "" || len([]rune(j.query)) > 200 {
		b.reply(ctx, j, commands.HelpText(commands.Telegram), nil)
		return
	}
	if !b.limits.Allow(uint64(m.From.ID)) {
		b.reply(ctx, j, music.UserLimitMessage, nil)
		return
	}
	if msg := enqueue(queue, j); msg != "" {
		b.reply(ctx, j, msg, nil)
	}
}

func enqueue(queue chan job, j job) string {
	if !release.Begin() {
		return release.Updating
	}
	select {
	case queue <- j:
		return ""
	default:
		release.End()
		return busy
	}
}

const busy = "Очередь заполнена. Попробуйте позже."

var scID = regexp.MustCompile("^sc_[0-9a-f]{32}$")

func buttonTitle(m *models.Message, data string) string {
	if m.ReplyMarkup == nil {
		return ""
	}
	for _, row := range m.ReplyMarkup.InlineKeyboard {
		for _, button := range row {
			if button.CallbackData == data {
				_, title, _ := strings.Cut(button.Text, " · ")
				return title
			}
		}
	}
	return ""
}

func (b *Bot) reply(ctx context.Context, j job, text string, keyboard *models.InlineKeyboardMarkup) {
	params := &tg.SendMessageParams{Text: text}
	if keyboard != nil {
		params.ReplyMarkup = keyboard
	}
	b.message(ctx, j, params)
}

func (b *Bot) message(ctx context.Context, j job, params *tg.SendMessageParams) {
	params.ChatID = j.chat
	params.MessageThreadID = j.thread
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
		msg = "YouTube ограничил запросы. В SoundCloud не удалось найти или загрузить трек."
	case errors.Is(err, errExpired):
		msg = "Срок действия кнопки истёк. Повторите поиск."
	case j.id == "":
		msg = "Поиск временно недоступен. Попробуйте позже."
	case errors.Is(err, tooLarge):
		msg = "Запись слишком большая. Выберите более короткую версию."
	case errors.Is(err, youtube.ErrNoAudio), errors.Is(err, youtube.ErrLive):
		msg = "У трека нет готовой дорожки M4A. Выберите другой результат."
	}
	replyCtx, stop := context.WithTimeout(parent, 8*time.Second)
	defer stop()
	b.reply(replyCtx, j, msg, nil)
}

func (b *Bot) execute(ctx context.Context, j job) error {
	if j.id != "" {
		return b.send(ctx, j)
	}
	return b.sources.Do(ctx, func(c *youtube.Client) error {
		results, err := b.search(ctx, c, j.query)
		if err == nil {
			b.buttons(ctx, j, "Выберите трек", results)
		}
		return err
	}, func() error { return b.offer(ctx, j) })
}

func soundID(v music.Candidate) string {
	sum := sha256.Sum256([]byte(v.URL))
	return fmt.Sprintf("sc_%x", sum[:16])
}

// Адрес длиннее лимита callback_data. Храним последние варианты в очереди Telegram.
func (b *Bot) offer(ctx context.Context, j job) error {
	if j.query == "" {
		return music.ErrNoTitle
	}
	v, err := b.scSearch(ctx, j.query)
	if err != nil {
		return err
	}
	b.recent[b.next] = v
	b.next = (b.next + 1) % len(b.recent)
	seconds := int(v.Duration)
	b.buttons(ctx, j, "YouTube ограничил запросы. Нашёл в SoundCloud", []result{{soundID(v), v.Title, fmt.Sprintf("%d:%02d", seconds/60, seconds%60)}})
	return nil
}

func (b *Bot) buttons(ctx context.Context, j job, message string, results []result) {
	if len(results) == 0 {
		b.reply(ctx, j, "Треки не найдены. Уточните название.", nil)
		return
	}
	keyboard := &models.InlineKeyboardMarkup{}
	for _, r := range results {
		button := models.InlineKeyboardButton{Text: r.Duration + " · " + r.Title, CallbackData: "track:" + r.ID}
		keyboard.InlineKeyboard = append(keyboard.InlineKeyboard, []models.InlineKeyboardButton{button})
	}
	b.reply(ctx, j, message, keyboard)
}
