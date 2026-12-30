// Package discord — команды бота и работа с голосовыми каналами.
package discord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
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

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/commands"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/info"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

const defaultBitrate = 64_000

func slashCommands() []discord.ApplicationCommandCreate {
	var result []discord.ApplicationCommandCreate
	for _, cmd := range commands.List(commands.Discord) {
		item := discord.SlashCommandCreate{Name: cmd.Name, Description: cmd.Description}
		if cmd.Name == commands.Play {
			item.Options = []discord.ApplicationCommandOption{
				discord.ApplicationCommandOptionString{Name: "link", Description: "Название трека или ссылка на YouTube", Required: true},
			}
		}
		if cmd.GuildOnly() {
			item.Contexts = []discord.InteractionContextType{discord.InteractionContextTypeGuild}
		}
		result = append(result, item)
	}
	return result
}

type library interface {
	Track(context.Context, string, int) (*music.Track, error)
}

type Bot struct {
	admin   info.Admin
	closed  bool
	workers sync.WaitGroup
	client  *bot.Client
	library library
	limits  music.UserLimits

	mu     sync.Mutex
	guilds map[snowflake.ID]*guild
	missed map[snowflake.ID][]missed // последние пропуски, живут дольше очереди
}

func New(token string, library *music.Library, admin info.Admin) (*Bot, error) {
	b := &Bot{admin: admin, library: library, guilds: map[snowflake.ID]*guild{}}
	client, err := disgo.New(token,
		bot.WithGatewayConfigOpts(gateway.WithIntents(gateway.IntentGuilds, gateway.IntentGuildVoiceStates)),
		// Для подсчёта слушателей достаточно сохранить участников-ботов.
		bot.WithCacheConfigOpts(
			cache.WithCaches(cache.FlagVoiceStates, cache.FlagChannels, cache.FlagMembers),
			cache.WithMemberCachePolicy(func(m discord.Member) bool { return m.User.Bot }),
		),
		bot.WithVoiceManagerConfigOpts(voice.WithDaveSessionCreateFunc(session.CreateFunc())),
		bot.WithEventListenerFunc(b.onCommand),
		bot.WithEventListenerFunc(b.onVoiceUpdate),
	)
	if err != nil {
		return nil, err
	}
	b.client = client
	return b, nil
}

// Start регистрирует команды и подключается к Discord.
func (b *Bot) Start(ctx context.Context) error {
	if _, err := b.client.Rest.SetGlobalCommands(b.client.ApplicationID, slashCommands()); err != nil {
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
	b.mu.Lock()
	b.closed = true
	for _, g := range b.guilds {
		g.clear()
	}
	b.mu.Unlock()
	b.workers.Wait()
	b.client.Close(ctx)
}

func (b *Bot) onCommand(e *events.ApplicationCommandInteractionCreate) {
	data := e.SlashCommandInteractionData()
	name := data.CommandName()
	cmd, known := commands.Lookup(commands.Discord, name)
	if err := e.DeferCreateMessage(!known || cmd.Private); err != nil {
		slog.Error("ответ на команду", "err", err)
		return
	}
	go func() {
		text, shared := cmd.Reply(commands.Discord, b.admin, uint64(e.User().ID))
		if !shared {
			text = "Эта команда доступна на сервере."
			if id := e.GuildID(); known && id != nil {
				text = b.control(*id, e.User().ID, name, strings.TrimSpace(data.String("link")))
			}
		}
		response := discord.NewMessageUpdate().WithContent(text).WithAllowedMentions(&discord.AllowedMentions{})
		if cmd.Links {
			response = response.WithSuppressEmbeds(true)
		}
		_, err := b.client.Rest.UpdateInteractionResponse(e.ApplicationID(), e.Token(), response)
		if err != nil {
			slog.Error("ответ на команду", "err", err)
		}
	}()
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
		b.leave(closeCtx, guildID)
		return nil, err
	}
	return conn, nil
}

func (b *Bot) leave(ctx context.Context, guildID snowflake.ID) {
	conn := b.client.VoiceManager.GetConn(guildID)
	if conn == nil {
		return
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
	case errors.Is(err, music.ErrBusy):
		return "Сейчас загружаются другие треки. Попробуй позже."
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
