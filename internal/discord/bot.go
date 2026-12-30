// Package discord — команды бота и работа с голосовыми каналами.
package discord

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/disgoorg/disgo"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/gateway"
	"github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"
	"github.com/thomas-vilte/dave-go/session"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/player"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

const defaultBitrate = 64_000

var commands = []discord.ApplicationCommandCreate{
	discord.SlashCommandCreate{
		Name:        "play",
		Description: "Включить трек в твоём голосовом канале",
		Contexts:    []discord.InteractionContextType{discord.InteractionContextTypeGuild},
		Options: []discord.ApplicationCommandOption{
			discord.ApplicationCommandOptionString{
				Name:        "link",
				Description: "Название трека или ссылка на YouTube",
				Required:    true,
			},
		},
	},
	discord.SlashCommandCreate{
		Name:        "stop",
		Description: "Остановить музыку и выйти из канала",
		Contexts:    []discord.InteractionContextType{discord.InteractionContextTypeGuild},
	},
}

type Bot struct {
	client  *bot.Client
	library *music.Library
	limits  music.UserLimits

	mu     sync.Mutex
	guilds map[snowflake.ID]*guild
}

// guild хранит, что играет на сервере. mu держим на время входа и выхода из канала.
type guild struct {
	pending    context.CancelFunc
	generation uint64
	mu         sync.Mutex
	stream     *player.Stream
}

func New(token string, library *music.Library) (*Bot, error) {
	b := &Bot{library: library, guilds: map[snowflake.ID]*guild{}}
	client, err := disgo.New(token,
		bot.WithGatewayConfigOpts(gateway.WithIntents(gateway.IntentGuilds, gateway.IntentGuildVoiceStates)),
		// Кэшируем только нужное: кто в каком канале и битрейт каналов.
		bot.WithCacheConfigOpts(cache.WithCaches(cache.FlagVoiceStates, cache.FlagChannels)),
		bot.WithVoiceManagerConfigOpts(voice.WithDaveSessionCreateFunc(session.CreateFunc())),
		bot.WithEventListenerFunc(b.onCommand),
		bot.WithEventListenerFunc(b.onVoiceLeave),
	)
	if err != nil {
		return nil, err
	}
	b.client = client
	return b, nil
}

// Start регистрирует команды и подключается к Discord.
func (b *Bot) Start(ctx context.Context) error {
	if _, err := b.client.Rest.SetGlobalCommands(b.client.ApplicationID, commands); err != nil {
		return fmt.Errorf("регистрация команд: %w", err)
	}
	return b.client.OpenGateway(ctx)
}

// InviteURL — ссылка, по которой бота добавляют на сервер.
func (b *Bot) InviteURL() string {
	perms := discord.PermissionViewChannel | discord.PermissionConnect | discord.PermissionSpeak
	return fmt.Sprintf("https://discord.com/oauth2/authorize?client_id=%s&scope=bot+applications.commands&permissions=%d",
		b.client.ApplicationID, perms)
}

func (b *Bot) Close(ctx context.Context) {
	b.client.Close(ctx)
}

func (b *Bot) onCommand(e *events.ApplicationCommandInteractionCreate) {
	if e.GuildID() == nil {
		return
	}
	if err := e.DeferCreateMessage(false); err != nil {
		slog.Error("ответ на команду", "err", err)
		return
	}
	// В отдельной горутине: пока обработчик занят, события голоса не приходят.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()

		reply := func(text string) {
			_, err := b.client.Rest.UpdateInteractionResponse(e.ApplicationID(), e.Token(),
				discord.NewMessageUpdate().WithContent(text).WithAllowedMentions(&discord.AllowedMentions{}))
			if err != nil {
				slog.Error("ответ на команду", "err", err)
			}
		}

		var text string
		switch data := e.SlashCommandInteractionData(); data.CommandName() {
		case "play":
			text = b.play(ctx, *e.GuildID(), e.User().ID, data.String("link"), func() {
				reply("Трек оборвался. Попробуй включить ещё раз.")
			})
		case "stop":
			text = b.stop(ctx, *e.GuildID())
		}
		reply(text)
	}()
}

// onVoiceLeave пишет в журнал любой выход бота: по команде, в конце трека или если его выгнали.
func (b *Bot) onVoiceLeave(e *events.GuildVoiceLeave) {
	if e.VoiceState.UserID == b.client.ApplicationID {
		slog.Info("вышел из канала", "guild", e.VoiceState.GuildID)
	}
}

// play включает трек и возвращает ответ. fail вызывается, если трек потом оборвался.
func (b *Bot) play(ctx context.Context, guildID, userID snowflake.ID, link string, fail func()) string {
	state, ok := b.client.Caches.VoiceState(guildID, userID)
	if !ok || state.ChannelID == nil {
		return "Сначала зайди в голосовой канал."
	}
	if !b.limits.Allow(uint64(userID)) {
		return music.UserLimitMessage
	}
	channelID := *state.ChannelID

	bitrate := defaultBitrate
	if ch, ok := b.client.Caches.GuildAudioChannel(channelID); ok {
		bitrate = ch.Bitrate()
	}

	g := b.guild(guildID)
	g.mu.Lock()
	if g.pending != nil {
		g.pending()
	}
	g.generation++
	request := g.generation
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	g.pending = cancel
	g.mu.Unlock()

	track, err := b.library.Track(ctx, link, bitrate)
	g.mu.Lock()
	defer g.mu.Unlock()
	if request != g.generation {
		if track != nil {
			track.Close()
		}
		return "Загрузка отменена."
	}
	g.pending = nil
	if err != nil {
		return explain(err)
	}
	state, ok = b.client.Caches.VoiceState(guildID, userID)
	if !ok || state.ChannelID == nil || *state.ChannelID != channelID {
		track.Close()
		return "Загрузка отменена. Ты вышел из канала."
	}
	conn, err := b.join(ctx, guildID, channelID)
	if err != nil {
		track.Close()
		slog.Error("вход в канал", "guild", guildID, "err", err)
		return "Не получилось зайти в канал. Проверь, что у бота есть права «Подключаться» и «Говорить»."
	}

	var stream *player.Stream
	stream = player.New(func(context.Context) io.Reader { return track }, func(err error) {
		if err != nil {
			fail()
		}
		b.finished(guildID, stream, err)
	})
	g.stream = stream
	conn.SetOpusFrameProvider(stream) // прежний трек закроется сам
	slog.Info("включил трек", "guild", guildID, "длина", track.Duration)
	return fmt.Sprintf("Играет: **%s** (%s)", track.Title, length(track.Duration))
}

// join возвращает соединение с нужным каналом. Если бот сидит в другом, переходит.
func (b *Bot) join(ctx context.Context, guildID, channelID snowflake.ID) (voice.Conn, error) {
	conn := b.client.VoiceManager.GetConn(guildID)
	if conn == nil {
		conn = b.client.VoiceManager.CreateConn(guildID)
	} else if id := conn.ChannelID(); id != nil && *id == channelID {
		return conn, nil
	}
	openCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := conn.Open(openCtx, channelID, false, true); err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		b.leave(closeCtx, guildID, b.guild(guildID))
		return nil, err
	}
	return conn, nil
}

// finished выходит из канала, если за это время не включили другой трек.
func (b *Bot) finished(guildID snowflake.ID, stream *player.Stream, err error) {
	if err != nil {
		slog.Error("трек оборвался", "guild", guildID, "err", err)
	} else {
		slog.Info("трек доиграл", "guild", guildID)
	}
	time.Sleep(time.Second) // даём последним кадрам дойти

	g := b.guild(guildID)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stream != stream {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b.leave(ctx, guildID, g)
}

func (b *Bot) stop(ctx context.Context, guildID snowflake.ID) string {
	g := b.guild(guildID)
	g.mu.Lock()
	defer g.mu.Unlock()
	pending := g.pending != nil
	if pending {
		g.pending()
		g.pending = nil
		g.generation++
	}
	if !b.leave(ctx, guildID, g) {
		if pending {
			return "Загрузка отменена."
		}
		return "Сейчас ничего не играет."
	}
	slog.Info("остановлен командой", "guild", guildID)
	return "Остановил."
}

func (b *Bot) leave(ctx context.Context, guildID snowflake.ID, g *guild) bool {
	if g.stream != nil {
		g.stream.Close()
		g.stream = nil
	}
	conn := b.client.VoiceManager.GetConn(guildID)
	if conn == nil {
		return false
	}
	conn.Close(ctx)

	// Discord подтверждает выход с задержкой. Если зайти раньше, это подтверждение
	// закроет уже новое соединение.
	for range 100 {
		if _, ok := b.client.Caches.VoiceState(guildID, b.client.ApplicationID); !ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return true
}

func (b *Bot) guild(id snowflake.ID) *guild {
	b.mu.Lock()
	defer b.mu.Unlock()
	g, ok := b.guilds[id]
	if !ok {
		g = &guild{}
		b.guilds[id] = g
	}
	return g
}

func explain(err error) string {
	switch {
	case errors.Is(err, youtube.ErrBadURL):
		return "Укажи название трека или ссылку на YouTube."
	case youtube.IsLimited(err):
		if errors.Is(err, music.ErrNoTitle) {
			return "YouTube ограничил запросы. Для поиска в SoundCloud укажи название вместо ссылки."
		}
		return "YouTube ограничил запросы. В SoundCloud не удалось найти или загрузить трек."
	case errors.Is(err, youtube.ErrNotFound):
		return "Трек не найден."
	case errors.Is(err, youtube.ErrLive):
		return "Прямые эфиры не поддерживаются."
	case errors.Is(err, youtube.ErrNoAudio):
		return "У этого видео нет подходящего звука."
	default:
		slog.Error("загрузка трека", "err", err)
		return "Не получилось загрузить трек."
	}
}

func length(d time.Duration) string {
	s := int(d.Seconds())
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}
