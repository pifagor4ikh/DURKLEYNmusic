package main

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/discord"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/info"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/release"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/telegram"
)

func main() {
	if err := run(); err != nil {
		slog.Error("бот остановлен", "err", err)
		os.Exit(1)
	}
}

func run() error {
	if release.ReadyFile != "" {
		for _, suffix := range []string{"", ".busy", ".pause"} {
			if err := os.Remove(release.ReadyFile + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	if err := loadEnv(".env"); err != nil {
		return err
	}

	token := os.Getenv("DISCORD_TOKEN")
	tgToken := os.Getenv("TELEGRAM_TOKEN")
	if token == "" && tgToken == "" {
		return errors.New("задайте DISCORD_TOKEN или TELEGRAM_TOKEN, см. .env.example")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	sources := music.NewSources(os.Getenv("YOUTUBE_COOKIES"))
	if token != "" {
		library, err := music.New(".cache/music", 512<<20, sources)
		if err != nil {
			return err
		}
		admin, err := info.ParseAdmin(os.Getenv("DISCORD_ADMIN_ID"))
		if err != nil {
			return errors.New("DISCORD_ADMIN_ID должен быть положительным числовым ID")
		}
		b, err := discord.New(token, library, admin)
		if err != nil {
			return err
		}
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			b.Close(ctx)
		}()
		if err := b.Start(ctx); err != nil {
			return err
		}
		slog.Info("Discord запущен", "добавить на сервер", b.InviteURL())
	}
	var tg *telegram.Bot
	if tgToken != "" {
		admin, err := info.ParseAdmin(os.Getenv("TELEGRAM_ADMIN_ID"))
		if err != nil {
			return errors.New("TELEGRAM_ADMIN_ID должен быть положительным числовым ID")
		}
		tg, err = telegram.New(tgToken, sources, admin)
		if err != nil {
			return err
		}
		slog.Info("Telegram запущен")
	}
	if release.ReadyFile != "" {
		if err := os.WriteFile(release.ReadyFile, nil, 0600); err != nil {
			return err
		}
		defer os.Remove(release.ReadyFile)
	}
	if tg != nil {
		tg.Start(ctx)
	} else {
		<-ctx.Done()
	}
	return nil
}

// loadEnv читает .env, если он есть. Уже заданные переменные не меняет.
func loadEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		key = strings.TrimSpace(key)
		if _, set := os.LookupEnv(key); !set {
			os.Setenv(key, strings.TrimSpace(value))
		}
	}
	return sc.Err()
}
