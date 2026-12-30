package telegram

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
)

const (
	maxPlaylist  = 100
	stopPrefix   = "stop:"
	repeatedList = "Этот плейлист уже отправляется или ждёт очереди."
)

// playlistRun — принятый плейлист от постановки в очередь до итога.
// Список Bot.runs защищён Bot.mu: кнопки и отправка работают в разных горутинах.
type playlistRun struct {
	token       string
	chat, owner int64
	list        string
	ctx         context.Context // отменяется кнопкой
	cancel      context.CancelFunc
}

// enqueueList ставит плейлист в очередь и сообщает об ожидании.
// Возвращает причину отказа.
func (b *Bot) enqueueList(ctx context.Context, j job, owner int64) string {
	b.mu.Lock()
	for _, r := range b.runs {
		if r.chat == j.chat && r.list == j.list {
			b.mu.Unlock()
			return repeatedList
		}
	}
	r := &playlistRun{token: rand.Text(), chat: j.chat, owner: owner, list: j.list}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	j.run = r
	if msg := enqueue(b.albums, j); msg != "" {
		b.mu.Unlock()
		r.cancel()
		return msg
	}
	ahead := len(b.runs)
	b.runs = append(b.runs, r)
	b.mu.Unlock()
	if ahead > 0 {
		b.reply(ctx, j, fmt.Sprintf("Плейлист в очереди. Перед ним — %d.", ahead))
	}
	return ""
}

func (b *Bot) forget(r *playlistRun) {
	if r == nil {
		return
	}
	r.cancel()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.runs = slices.DeleteFunc(b.runs, func(v *playlistRun) bool { return v == r })
}

func (b *Bot) findRun(chat int64, token string) *playlistRun {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.runs {
		if r.chat == chat && r.token == token {
			return r
		}
	}
	return nil
}

// stopList обрабатывает кнопку остановки и возвращает ответ на нажатие.
func (b *Bot) stopList(ctx context.Context, q *models.CallbackQuery) string {
	m := q.Message.Message
	if m == nil {
		return "Кнопка недоступна."
	}
	r := b.findRun(m.Chat.ID, strings.TrimPrefix(q.Data, stopPrefix))
	if r == nil {
		return "Плейлист уже завершён."
	}
	if m.Chat.Type != "private" && q.From.ID != r.owner {
		if !b.limits.Allow(uint64(q.From.ID)) {
			return music.UserLimitMessage
		}
		admins, err := b.api.GetChatAdministrators(ctx, &tg.GetChatAdministratorsParams{ChatID: m.Chat.ID})
		if err != nil {
			return "Не удалось проверить права. Попробуйте ещё раз."
		}
		if !slices.ContainsFunc(admins, func(a models.ChatMember) bool {
			return a.Owner != nil && a.Owner.User != nil && a.Owner.User.ID == q.From.ID ||
				a.Administrator != nil && a.Administrator.User.ID == q.From.ID
		}) {
			return "Остановить может автор запроса или администратор."
		}
	}
	r.cancel()
	return "Останавливаю."
}

// announce сообщает о начале плейлиста и возвращает ID сообщения с кнопкой.
func (b *Bot) announce(ctx context.Context, j job, text string) int {
	params := &tg.SendMessageParams{ChatID: j.chat, MessageThreadID: j.thread, Text: text}
	if j.run != nil {
		params.ReplyMarkup = &models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{
			{Text: "Остановить", CallbackData: stopPrefix + j.run.token},
		}}}
	}
	m, err := b.api.SendMessage(ctx, params)
	if err != nil {
		return 0
	}
	return m.ID
}
