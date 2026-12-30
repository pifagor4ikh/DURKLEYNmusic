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
	"slices"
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
	menu      *tg.SendMessageParams // готовое меню для повторной отправки
	retried   bool
	last      bool // уведомление об отказе, больше не повторяем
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
	used          [128]menuID
	nextUsed      int
}

type menuID struct {
	chat    int64
	message int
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
	return b, cleanTemp()
}

// cleanTemp удаляет файлы, оставшиеся после аварийной остановки.
func cleanTemp() error {
	files, err := filepath.Glob(filepath.Join(".tmp", tempPrefix+"*"))
	if err != nil {
		return err
	}
	for _, name := range files {
		if err := os.RemoveAll(name); err != nil {
			return err
		}
	}
	return nil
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
				menu := menuID{m.Chat.ID, m.ID}
				if slices.Contains(b.used[:], menu) {
					answer = "Трек уже выбран."
				} else if !b.limits.Allow(uint64(q.From.ID)) {
					answer = music.UserLimitMessage
				} else {
					answer = enqueue(b.queue, job{chat: m.Chat.ID, thread: topic(m), id: id, query: title})
					if answer == "" {
						answer = "Отправлю трек."
						// Нажатия, сделанные до удаления меню, могут прийти позже.
						b.used[b.nextUsed] = menu
						b.nextUsed = (b.nextUsed + 1) % len(b.used)
						defer removeMenu(ctx, api, menu)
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
	j := job{chat: m.Chat.ID, thread: topic(m), query: strings.TrimSpace(m.Text)}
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
			b.reply(ctx, j, "Статистика доступна администратору в личном чате с ботом.")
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
		b.reply(ctx, j, commands.HelpText(commands.Telegram))
		return
	}
	if !b.limits.Allow(uint64(m.From.ID)) {
		b.reply(ctx, j, music.UserLimitMessage)
		return
	}
	if msg := enqueue(queue, j); msg != "" {
		b.reply(ctx, j, msg)
	}
}

// Вне тем форума Telegram заполняет message_thread_id у ответов на сообщения,
// но не принимает это значение при отправке.
func topic(m *models.Message) int {
	if m.IsTopicMessage {
		return m.MessageThreadID
	}
	return 0
}

func removeMenu(ctx context.Context, api *tg.Bot, menu menuID) {
	if _, err := api.DeleteMessage(ctx, &tg.DeleteMessageParams{ChatID: menu.chat, MessageID: menu.message}); err == nil {
		return
	}
	// Сообщения старше 48 часов удалить нельзя, но кнопки можно убрать.
	if _, err := api.EditMessageReplyMarkup(ctx, &tg.EditMessageReplyMarkupParams{ChatID: menu.chat, MessageID: menu.message}); err != nil {
		slog.Warn("не удалось убрать меню Telegram")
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

func (b *Bot) reply(ctx context.Context, j job, text string) {
	b.message(ctx, j, &tg.SendMessageParams{Text: text})
}

func (b *Bot) message(ctx context.Context, j job, params *tg.SendMessageParams) error {
	params.ChatID = j.chat
	params.MessageThreadID = j.thread
	_, err := b.api.SendMessage(ctx, params)
	if err != nil && ctx.Err() == nil {
		slog.Warn("не удалось отправить сообщение в Telegram")
	}
	return err
}

const (
	searchTimeout = 20 * time.Second
	sendTimeout   = 5 * time.Minute
	maxRetryDelay = 5 * time.Minute
)

type retry struct {
	job job
	at  time.Time
}

const telegramLimited = "Telegram ограничил отправку. Повторите поиск позже."

// giveUp удаляет файлы и заменяет отправку уведомлением. Оно придёт после той же паузы.
func (r *retry) giveUp() {
	j := r.job
	j.delivery.clear()
	r.job = job{delivery: j.delivery, chat: j.chat, thread: j.thread, retried: true, last: true,
		menu: &tg.SendMessageParams{Text: telegramLimited}}
}

// process возвращает задание, если Telegram попросил повторить отправку позже.
func (b *Bot) process(parent context.Context, j job) *retry {
	if j.delivery == nil {
		j.delivery = &delivery{}
	}
	err := b.execute(parent, j)
	var limited *tg.TooManyRequestsError
	if errors.As(err, &limited) && !j.last && parent.Err() == nil {
		delay := time.Minute
		if limited.RetryAfter > 0 {
			delay = time.Duration(limited.RetryAfter) * time.Second
		}
		if delay <= maxRetryDelay {
			var menu *unsentMenu
			if errors.As(err, &menu) {
				j.menu = menu.params
			}
			r := &retry{j, time.Now().Add(delay)}
			if j.retried {
				r.giveUp()
			}
			r.job.retried = true
			return r
		}
	}
	j.delivery.clear()
	if err == nil || j.last || parent.Err() != nil {
		return nil
	}
	msg := "Не удалось отправить трек. Повторите поиск и выберите другой результат."
	switch {
	case limited != nil:
		msg = telegramLimited
	case errors.Is(err, music.ErrBusy):
		msg = "Сейчас загружаются другие треки. Повторите поиск позже."
	case youtube.IsLimited(err):
		msg = "YouTube ограничил запросы. В SoundCloud не удалось найти или загрузить трек."
	case errors.Is(err, errExpired):
		msg = "Срок действия кнопки истёк. Повторите поиск."
	case j.id == "":
		msg = "Поиск временно недоступен. Попробуйте позже."
	case errors.Is(err, tooLarge):
		msg = "Запись слишком большая. Повторите поиск и выберите более короткую версию."
	case errors.Is(err, youtube.ErrNoAudio), errors.Is(err, youtube.ErrLive):
		msg = "У трека нет готовой дорожки M4A. Повторите поиск и выберите другой результат."
	}
	b.notice(parent, j, msg)
	return nil
}

func (b *Bot) execute(ctx context.Context, j job) error {
	if j.menu != nil {
		return b.sendMenu(ctx, j, j.menu)
	}
	if j.id != "" {
		return b.send(ctx, j)
	}
	title := "Выберите трек"
	var results []result
	err := b.sources.Do(ctx, searchTimeout, func(ctx context.Context, c *youtube.Client) error {
		var err error
		results, err = b.search(ctx, c, j.query)
		return err
	}, func(ctx context.Context) error {
		var err error
		title = soundCloudMenu
		results, err = b.offer(ctx, j)
		return err
	})
	if err != nil {
		return err
	}
	return b.buttons(ctx, j, title, results)
}

const soundCloudMenu = "YouTube ограничил запросы. Нашёл в SoundCloud"

func soundID(v music.Candidate) string {
	sum := sha256.Sum256([]byte(v.URL))
	return fmt.Sprintf("sc_%x", sum[:16])
}

// Адрес длиннее лимита callback_data. Храним последние варианты в очереди Telegram.
func (b *Bot) offer(ctx context.Context, j job) ([]result, error) {
	if j.query == "" {
		return nil, music.ErrNoTitle
	}
	v, err := b.scSearch(ctx, j.query)
	if err != nil {
		return nil, err
	}
	b.recent[b.next] = v
	b.next = (b.next + 1) % len(b.recent)
	seconds := int(v.Duration)
	return []result{{soundID(v), v.Title, fmt.Sprintf("%d:%02d", seconds/60, seconds%60)}}, nil
}

func (b *Bot) buttons(ctx context.Context, j job, message string, results []result) error {
	if len(results) == 0 {
		return b.sendMenu(ctx, j, &tg.SendMessageParams{Text: "Треки не найдены. Уточните название."})
	}
	keyboard := &models.InlineKeyboardMarkup{}
	for _, r := range results {
		button := models.InlineKeyboardButton{Text: r.Duration + " · " + r.Title, CallbackData: "track:" + r.ID}
		keyboard.InlineKeyboard = append(keyboard.InlineKeyboard, []models.InlineKeyboardButton{button})
	}
	return b.sendMenu(ctx, j, &tg.SendMessageParams{Text: message, ReplyMarkup: keyboard})
}

// unsentMenu хранит готовое меню, чтобы не повторять поиск после паузы Telegram.
type unsentMenu struct {
	error
	params *tg.SendMessageParams
}

func (e *unsentMenu) Unwrap() error { return e.error }

func (b *Bot) sendMenu(parent context.Context, j job, params *tg.SendMessageParams) error {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	err := b.message(ctx, j, params)
	if tg.IsTooManyRequestsError(err) {
		return &unsentMenu{err, params}
	}
	return nil
}
