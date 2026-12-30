package discord

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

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
		line := []rune(strings.Join(strings.Fields(name), " "))
		if len(line) > 80 {
			line = append(line[:79], '…')
		}
		fmt.Fprintf(&out, "%s %s\n", label, string(line))
	}
	return strings.TrimSpace(out.String())
}

func (b *Bot) control(id, user snowflake.ID, cmd, query string) string {
	state, ok := b.client.Caches.VoiceState(id, user)
	b.mu.Lock()
	g := b.guilds[id]
	if cmd == commands.Queue {
		text := g.list()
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
	load, stop := context.WithTimeout(ctx, 3*time.Minute)
	defer stop()
	track, err := b.library.Track(load, r.query, bitrate)
	if ctx.Err() != nil || !b.listeners(id, channel) {
		if track != nil {
			track.Close()
		}
		return "Загрузка отменена."
	}
	if err != nil {
		return explain(err)
	}
	conn, err := b.join(load, id, channel)
	stop()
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
