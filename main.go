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
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
)

func main() {
	if err := run(); err != nil {
		slog.Error("бот остановлен", "err", err)
		os.Exit(1)
	}
}

func run() error {
	if err := loadEnv(".env"); err != nil {
		return err
	}
	token := os.Getenv("DISCORD_TOKEN")
	if token == "" {
		return errors.New("не задан DISCORD_TOKEN, см. .env.example")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	library, err := music.New(".cache/music", 512<<20)
	if err != nil {
		return err
	}
	b, err := discord.New(token, library)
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
	slog.Info("бот запущен", "добавить на сервер", b.InviteURL())
	<-ctx.Done()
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
