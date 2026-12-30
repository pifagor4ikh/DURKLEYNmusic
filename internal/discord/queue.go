package discord

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/commands"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/player"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/release"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

// Очереди защищены Bot.mu. У каждого активного сервера одна горутина,
// которая загружает треки и управляет соединением вне блокировки.
type guild struct {
	channel   snowflake.ID
	items     []*request
	cancel    context.CancelFunc
	connected bool
}

type request struct {
	query   string
	playing string
	reply   chan string
}

func (r *request) respond(text string) {
	if r.reply != nil {
		r.reply <- text
		r.reply = nil
	}
}

func (g *guild) clear() {
	if len(g.items) > 0 {
		g.skip()
	}
	g.items = nil
}

func (g *guild) skip() {
	g.items[0].respond("Загрузка отменена.")
	if g.cancel != nil {
		g.cancel()
		g.cancel = nil
	}
	g.items[0] = nil
	g.items = g.items[1:]
}

func (g *guild) list() string {
	if g == nil || len(g.items) == 0 {
		return "Очередь пуста."
	}
	var out strings.Builder
	for i, r := range g.items {
		label := fmt.Sprintf("%d.", i)
		name := r.query
		if i == 0 {
			label = "Загрузка:"
			if r.playing != "" {
				label = "Играет:"
				name = r.playing
			}
		}
		fmt.Fprintf(&out, "%s %s\n", label, shorten(name, 80))
	}
	return strings.TrimSpace(out.String())
}

func shorten(s string, limit int) string {
	line := []rune(strings.Join(strings.Fields(s), " "))
	if len(line) > limit {
		line = append(line[:limit-1], '…')
	}
	return string(line)
}

const (
	maxMissed   = 3
	missedTTL   = time.Hour
	maxResponse = 2000 // лимит сообщения Discord
)

// missed — трек из очереди, который не удалось включить.
type missed struct {
	query, reason string
	at            time.Time
}

// miss вызывается под Bot.mu.
func (b *Bot) miss(id snowflake.ID, query, reason string) {
	if b.missed == nil {
		b.missed = map[snowflake.ID][]missed{}
	}
	now := time.Now()
	for guild, list := range b.missed {
		if now.Sub(list[len(list)-1].at) > missedTTL {
			delete(b.missed, guild)
		}
	}
	list := append(b.missed[id], missed{shorten(query, 80), reason, now})
	b.missed[id] = slices.Clone(list[max(0, len(list)-maxMissed):])
}

// queueText вызывается под Bot.mu. Новые пропуски идут первыми.
func (b *Bot) queueText(id snowflake.ID) string {
	text := b.guilds[id].list()
	header := "\n\nНе удалось включить:"
	for _, m := range slices.Backward(b.missed[id]) {
		line := fmt.Sprintf("%s\n%s — %s", header, m.query, m.reason)
		if time.Since(m.at) > missedTTL || len(utf16.Encode([]rune(text+line))) > maxResponse {
			break
		}
		text += line
		header = ""
	}
	return text
}

func (b *Bot) control(id, user snowflake.ID, cmd, query string) string {
	state, ok := b.client.Caches.VoiceState(id, user)
	b.mu.Lock()
	if cmd == commands.Queue {
		text := b.queueText(id)
		b.mu.Unlock()
		return text
	}
	if !ok || state.ChannelID == nil {
		b.mu.Unlock()
		return "Сначала зайди в голосовой канал."
	}
	if cmd == commands.Play && !b.limits.Allow(uint64(user)) {
		b.mu.Unlock()
		return music.UserLimitMessage
	}
	text, wait := b.command(id, *state.ChannelID, cmd, query)
	b.mu.Unlock()
	if wait != nil {
		return <-wait
	}
	return text
}

// command вызывается под Bot.mu. Только первый запрос ждёт начала игры.
func (b *Bot) command(id, channel snowflake.ID, cmd, query string) (string, <-chan string) {
	if b.closed {
		return "Бот завершает работу.", nil
	}
	g := b.guilds[id]
	if g != nil && g.channel != channel {
		return "На сервере уже занят другой голосовой канал.", nil
	}
	switch cmd {
	case commands.Stop, commands.Skip:
		if g == nil || len(g.items) == 0 {
			return "Сейчас ничего не играет.", nil
		}
		if cmd == commands.Skip {
			g.skip()
			return "Пропустил трек.", nil
		}
		g.clear()
		return "Остановил музыку и очистил очередь.", nil
	case commands.Play:
	default:
		return "Неизвестная команда.", nil
	}
	if _, _, err := youtube.Query(query); err != nil {
		return explain(err), nil
	}
	if g == nil {
		if !release.Begin() {
			return release.Updating, nil
		}
		g = &guild{channel: channel}
		b.guilds[id] = g
		b.workers.Add(1)
		go b.run(id, g)
	}
	// Весь список должен помещаться в один ответ даже с эмодзи.
	if len(g.items) >= 11 {
		return "В очереди уже 10 треков. Дождись свободного места.", nil
	}
	r := &request{query: query}
	g.items = append(g.items, r)
	if len(g.items) == 1 {
		r.reply = make(chan string, 1)
		return "", r.reply
	}
	return fmt.Sprintf("Добавил в очередь. Позиция — %d.", len(g.items)-1), nil
}

func (b *Bot) run(id snowflake.ID, g *guild) {
	defer b.workers.Done()
	defer release.End()
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		if len(g.items) == 0 {
			g.connected = false
			b.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			b.leave(ctx, id)
			cancel()
			b.mu.Lock()
			if len(g.items) == 0 {
				delete(b.guilds, id)
				return
			}
		}
		r := g.items[0]
		ctx, cancel := context.WithCancel(context.Background())
		g.cancel = cancel
		b.mu.Unlock()
		msg := b.play(ctx, id, g, r)
		cancel()
		b.mu.Lock()
		if len(g.items) > 0 && g.items[0] == r {
			if msg != "" && r.reply == nil {
				slog.Warn("трек из очереди пропущен", "сервер", id, "причина", msg)
				b.miss(id, r.query, msg)
			}
			r.respond(msg)
			g.skip()
		}
	}
}

func (b *Bot) play(ctx context.Context, id snowflake.ID, g *guild, r *request) string {
	channel := g.channel
	if !b.listeners(id, channel) {
		return "В канале нет слушателей."
	}
	bitrate := defaultBitrate
	if ch, ok := b.client.Caches.GuildAudioChannel(channel); ok && ch.Bitrate() > 0 {
		bitrate = ch.Bitrate()
	}
	track, err := b.library.Track(ctx, r.query, bitrate)
	if ctx.Err() != nil || !b.listeners(id, channel) {
		if track != nil {
			track.Close()
		}
		return "Загрузка отменена."
	}
	if err != nil {
		return explain(err)
	}
	conn, err := b.join(ctx, id, channel)
	if err != nil {
		track.Close()
		if ctx.Err() != nil {
			return "Загрузка отменена."
		}
		slog.Error("вход в канал", "сервер", id, "err", err)
		return "Не получилось зайти в канал. Проверь права бота."
	}
	b.mu.Lock()
	if ctx.Err() != nil {
		b.mu.Unlock()
		track.Close()
		return "Загрузка отменена."
	}
	g.connected = true
	r.playing = fmt.Sprintf("%s (%s)", track.Title, length(track.Duration))
	r.respond(fmt.Sprintf("Играет: **%.400s**", r.playing))
	b.mu.Unlock()
	end := make(chan error, 1)
	stream := player.New(func(context.Context) io.Reader { return track }, func(err error) { end <- err })
	defer stream.Close()
	conn.SetOpusFrameProvider(stream)
	select {
	case <-ctx.Done():
	case <-stream.Done():
	case err := <-end:
		if err != nil {
			slog.Error("трек оборвался", "сервер", id, "err", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
	return ""
}

func (b *Bot) listeners(id, channel snowflake.ID) bool {
	for state := range b.client.Caches.VoiceStates(id) {
		if state.UserID == b.client.ApplicationID || state.ChannelID == nil || *state.ChannelID != channel {
			continue
		}
		if member, ok := b.client.Caches.Member(id, state.UserID); !ok || !member.User.Bot {
			return true
		}
	}
	return false
}

func (b *Bot) onVoiceUpdate(e *events.GuildVoiceStateUpdate) {
	s := e.VoiceState
	b.mu.Lock()
	defer b.mu.Unlock()
	g := b.guilds[s.GuildID]
	if g == nil {
		return
	}
	if s.UserID == b.client.ApplicationID {
		if g.connected && (s.ChannelID == nil || *s.ChannelID != g.channel) {
			g.clear()
		}
		return
	}
	if e.OldVoiceState.ChannelID != nil && *e.OldVoiceState.ChannelID == g.channel && !b.listeners(s.GuildID, g.channel) {
		g.clear()
	}
}
