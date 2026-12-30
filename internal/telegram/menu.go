package telegram

import (
	"context"
	"log/slog"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/commands"
)

// menu — команды для подсказки при вводе «/». /start Telegram предлагает сам.
func menu(admin bool) []models.BotCommand {
	var list []models.BotCommand
	for _, c := range commands.List(commands.Telegram) {
		if c.Name != commands.Start && (admin || !c.Private) {
			list = append(list, models.BotCommand{Command: c.Name, Description: c.Description})
		}
	}
	return list
}

// setMenu обновляет подсказки. Без них бот работает, поэтому ошибка не мешает запуску.
func (b *Bot) setMenu(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	set := func(scope models.BotCommandScope, admin bool) {
		if _, err := b.api.SetMyCommands(ctx, &tg.SetMyCommandsParams{Commands: menu(admin), Scope: scope}); err != nil && ctx.Err() != context.Canceled {
			slog.Warn("не удалось обновить меню команд Telegram", "для администратора", admin)
		}
	}
	set(&models.BotCommandScopeAllPrivateChats{}, false)
	set(&models.BotCommandScopeAllGroupChats{}, false)
	if b.admin != 0 {
		// Telegram откажет, если администратор ещё не писал боту.
		set(&models.BotCommandScopeChat{ChatID: int64(b.admin)}, true)
	}
}
