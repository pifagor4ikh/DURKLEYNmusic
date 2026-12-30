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
	"sync"
	"time"
	"unicode"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/commands"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/info"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/release"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type job struct {
	findAlbum bool
	delivery  *delivery
	chat      int64
	thread    int
	query, id string
	list      string
	run       *playlistRun          // только для плейлистов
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
	albumSearch   func(context.Context, *youtube.Client, string) ([]youtube.Album, error)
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
	mu            sync.Mutex
	runs          []*playlistRun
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
		albumSearch: func(ctx context.Context, c *youtube.Client, q string) ([]youtube.Album, error) {
			return c.Albums(ctx, q)
		},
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
	b.setMenu(ctx)
	b.api.Start(ctx)
	cancel()
	<-done
}

func (b *Bot) handle(ctx context.Context, api *tg.Bot, u *models.Update) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if q := u.CallbackQuery; q != nil {
		if strings.HasPrefix(q.Data, stopPrefix) {
			_, _ = api.AnswerCallbackQuery(ctx, &tg.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: b.stopList(ctx, q)})
			return
		}
		answer, menu := b.selectButton(ctx, q)
		if menu != nil {
			defer removeMenu(ctx, api, *menu)
		}
		_, _ = api.AnswerCallbackQuery(ctx, &tg.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: answer})
		return
	}
	m := u.Message
	if m == nil || m.Text == "" || m.From == nil {
		return
	}
	// Анонимный администратор пишет через служебного бота от имени чата.
	sender := m.From.ID
	if m.SenderChat != nil {
		sender = m.SenderChat.ID
	} else if m.From.IsBot {
		return
	}
	j := job{chat: m.Chat.ID, thread: topic(m), query: strings.TrimSpace(m.Text)}
	if strings.HasPrefix(j.query, "/") {
		cmd, arg := cutSpace(j.query)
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
		j.findAlbum = command.Name == commands.Album
		if !j.findAlbum && command.Name != commands.Search {
			return
		}
		j.query = arg
	} else if m.Chat.Type != "private" {
		return
	}
	if prefix, name := cutSpace(j.query); !j.findAlbum && name != "" && strings.EqualFold(prefix, "альбом") {
		j.findAlbum = true
		j.query = name
	}
	if id, ok := youtube.PlaylistID(j.query); ok && youtube.IsMix(id) {
		video, ok := youtube.VideoID(j.query)
		if !ok {
			b.reply(ctx, j, "Миксы YouTube не поддерживаются. Отправьте ссылку на видео или обычный плейлист.")
			return
		}
		j.id, j.query, j.findAlbum = video, "", false
	} else if ok {
		j.list = id
		j.query = ""
	} else if j.query == "" || len([]rune(j.query)) > 200 {
		b.reply(ctx, j, commands.HelpText(commands.Telegram))
		return
	}
	if !b.limits.Allow(uint64(sender)) {
		b.reply(ctx, j, music.UserLimitMessage)
		return
	}
	if msg := b.accept(ctx, j, sender); msg != "" {
		b.reply(ctx, j, msg)
	}
}

// cutSpace отделяет первое слово по любому пробельному символу.
func cutSpace(s string) (word, rest string) {
	if i := strings.IndexFunc(s, unicode.IsSpace); i >= 0 {
		return s[:i], strings.TrimSpace(s[i:])
	}
	return s, ""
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

func (b *Bot) accept(ctx context.Context, j job, owner int64) string {
	if j.list != "" {
		return b.enqueueList(ctx, j, owner)
	}
	return enqueue(b.queue, j)
}

func (b *Bot) selectButton(ctx context.Context, q *models.CallbackQuery) (string, *menuID) {
	const invalid = "Кнопка недоступна."
	m := q.Message.Message
	if m == nil {
		return invalid, nil
	}
	label := buttonLabel(m, q.Data)
	if label == "" {
		return invalid, nil
	}
	j := job{chat: m.Chat.ID, thread: topic(m)}
	answer := "Отправлю трек."
	kind, id, _ := strings.Cut(q.Data, ":")
	switch {
	case kind == "track" && (videoID.MatchString(id) || scID.MatchString(id)):
		j.id = id
		_, j.query, _ = strings.Cut(label, " · ")
		if j.query == "" {
			return invalid, nil
		}
	case kind == "album" && youtube.ValidAlbumID(id):
		j.list, answer = id, "Отправлю треки по порядку."
	case q.Data == "findAlbum":
		_, query, ok := strings.Cut(m.Text, "\n")
		if !ok || query == "" || len([]rune(query)) > 200 {
			return invalid, nil
		}
		j.query, j.findAlbum, answer = query, true, "Ищу альбом."
	default:
		return invalid, nil
	}
	menu := menuID{m.Chat.ID, m.ID}
	if slices.Contains(b.used[:], menu) {
		return "Вы уже сделали выбор.", nil
	}
	if !b.limits.Allow(uint64(q.From.ID)) {
		return music.UserLimitMessage, nil
	}
	if msg := b.accept(ctx, j, q.From.ID); msg != "" {
		return msg, nil
	}
	b.used[b.nextUsed] = menu
	b.nextUsed = (b.nextUsed + 1) % len(b.used)
	return answer, &menu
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

func buttonLabel(m *models.Message, data string) string {
	if m.ReplyMarkup == nil {
		return ""
	}
	for _, row := range m.ReplyMarkup.InlineKeyboard {
		for _, button := range row {
			if button.CallbackData == data {
				return button.Text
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
	case chatBlocked(err):
		msg = blockedMessage
	case errors.Is(err, music.ErrBusy):
		msg = "Сейчас загружаются другие треки. Повторите поиск позже."
	case j.findAlbum && youtube.IsLimited(err):
		msg = "YouTube ограничил запросы. Повторите поиск альбома через минуту."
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
	if j.findAlbum {
		return b.findAlbums(ctx, j)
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

func (b *Bot) findAlbums(ctx context.Context, j job) error {
	var albums []youtube.Album
	err := b.sources.Do(ctx, searchTimeout, func(ctx context.Context, c *youtube.Client) error {
		var err error
		albums, err = b.albumSearch(ctx, c, j.query)
		return err
	}, func(context.Context) error { return youtube.ErrLimited })
	if err != nil {
		return err
	}
	if len(albums) == 0 {
		return b.sendMenu(ctx, j, &tg.SendMessageParams{Text: "Альбомы не найдены. Уточните название или добавьте исполнителя."})
	}
	keyboard := &models.InlineKeyboardMarkup{}
	for _, a := range albums {
		title := a.Title
		if a.Details != "" {
			title += " · " + a.Details
		}
		keyboard.InlineKeyboard = append(keyboard.InlineKeyboard, []models.InlineKeyboardButton{{Text: title, CallbackData: "album:" + a.ID}})
	}
	return b.sendMenu(ctx, j, &tg.SendMessageParams{Text: "Выберите альбом. Отправлю каждый трек отдельным файлом.", ReplyMarkup: keyboard})
}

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
		message = "Треки не найдены."
	}
	keyboard := &models.InlineKeyboardMarkup{}
	for _, r := range results {
		button := models.InlineKeyboardButton{Text: r.Duration + " · " + r.Title, CallbackData: "track:" + r.ID}
		keyboard.InlineKeyboard = append(keyboard.InlineKeyboard, []models.InlineKeyboardButton{button})
	}
	if message != soundCloudMenu {
		message += "\n" + j.query
		keyboard.InlineKeyboard = append(keyboard.InlineKeyboard, []models.InlineKeyboardButton{{Text: "Искать альбом", CallbackData: "findAlbum"}})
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
