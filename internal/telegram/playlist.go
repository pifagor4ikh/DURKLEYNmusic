package telegram

import (
	"context"
	"errors"
	"fmt"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/release"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type album struct {
	progress             delivery
	job                  job
	ids                  []string
	sent, skipped, large int
	waiting              bool
}

// Один обработчик на все загрузки. Пока между файлами идёт пауза,
// можно обслуживать обычные запросы, не занимая очередь источников.
func (b *Bot) work(ctx context.Context) {
	var current *album
	defer func() {
		if current != nil {
			current.progress.clear()
		}
	}()
	var next <-chan time.Time
	for ctx.Err() == nil {
		albums := b.albums
		if current != nil {
			albums = nil
		}
		select {
		case <-ctx.Done():
			return
		case j := <-b.queue:
			b.process(ctx, j)
			release.End()
		case j := <-albums:
			current = b.openAlbum(ctx, j)
			if current != nil {
				next = time.After(current.interval())
			} else {
				release.End()
			}
		case <-next:
			next = nil
			if len(current.ids) == 0 {
				current.finish(ctx, b)
				release.End()
				current = nil
				continue
			}
			delay := current.step(ctx, b)
			next = time.After(delay)
		}
	}
}

func (a *album) interval() time.Duration {
	if a.job.chat < 0 {
		return 3200 * time.Millisecond
	}
	return 1100 * time.Millisecond
}

func (b *Bot) openAlbum(parent context.Context, j job) *album {
	ctx, cancel := context.WithTimeout(parent, time.Minute)
	defer cancel()
	a := &album{job: j}
	err := b.sources.Do(ctx, func(c *youtube.Client) error {
		var err error
		a.ids, err = b.playlist(ctx, c, j.list)
		return err
	}, func() error { return youtube.ErrLimited })
	if parent.Err() != nil {
		return nil
	}
	switch {
	case youtube.IsLimited(err):
		b.notice(parent, j, "YouTube ограничил запросы. Попробуйте отправить ссылку через минуту.")
	case err != nil || len(a.ids) == 0:
		b.notice(parent, j, "Не удалось открыть плейлист. Проверьте ссылку и доступ к нему.")
	default:
		b.notice(parent, j, fmt.Sprintf("Треков в плейлисте — %d. Отправлю каждый отдельным файлом.", len(a.ids)))
		return a
	}
	return nil
}

func (b *Bot) notice(parent context.Context, j job, message string) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	b.reply(ctx, j, message, nil)
}

func (a *album) step(parent context.Context, b *Bot) time.Duration {
	j := a.job
	j.id = a.ids[0]
	j.delivery = &a.progress
	if !videoID.MatchString(j.id) {
		a.ids = a.ids[1:]
		a.skipped++
		return a.interval()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	keep := false
	defer func() {
		if !keep {
			a.progress.clear()
		}
	}()
	err := b.send(ctx, j)
	var limited *tg.TooManyRequestsError
	switch {
	case err == nil:
		a.sent++
	case errors.Is(err, tooLarge):
		a.large++
	case errors.Is(err, tg.ErrorForbidden):
		a.skipped += len(a.ids)
		a.ids = nil
		return a.interval()
	case youtube.IsLimited(err) || errors.As(err, &limited):
		// После паузы проверяем доступ один раз. При повторном отказе освобождаем очередь.
		delay := time.Minute
		if limited != nil && limited.RetryAfter > 0 {
			delay = max(a.interval(), time.Duration(limited.RetryAfter)*time.Second)
		}
		if a.waiting {
			a.skipped += len(a.ids)
			a.ids = nil
		}
		keep = !a.waiting && limited != nil
		a.waiting = true
		return delay
	default:
		a.skipped++
	}
	a.waiting = false
	a.ids = a.ids[1:]
	return a.interval()
}

func (a *album) finish(ctx context.Context, b *Bot) {
	b.notice(ctx, a.job, fmt.Sprintf("Отправлено — %d. Слишком большие файлы — %d. Другие пропуски — %d.", a.sent, a.large, a.skipped))
}
