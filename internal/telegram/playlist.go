package telegram

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/release"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

const maxDelayed = 4

type album struct {
	progress             delivery
	job                  job
	ids                  []string
	sent, skipped, large int
	waiting, blocked     bool
	message              int             // сообщение с кнопкой остановки
	ctx                  context.Context // отменяется кнопкой или при выходе
	cancel               context.CancelFunc
}

// Один обработчик на все загрузки. Пока между файлами идёт пауза,
// можно обслуживать обычные запросы, не занимая очередь источников.
func (b *Bot) work(ctx context.Context) {
	var current *album
	var delayed []retry
	defer func() {
		if current != nil {
			current.progress.clear()
		}
		for _, r := range delayed {
			r.job.delivery.clear()
		}
	}()
	run := func(j job) {
		if r := b.process(ctx, j); r != nil {
			// Ждущие повтора файлы лежат на диске, поэтому ограничиваем их число.
			files := 0
			for _, d := range delayed {
				if d.job.delivery.dir != "" {
					files++
				}
			}
			if r.job.delivery.dir != "" && files >= maxDelayed {
				r.giveUp()
			}
			delayed = append(delayed, *r)
			slices.SortFunc(delayed, func(a, b retry) int { return a.at.Compare(b.at) })
			return
		}
		release.End()
	}
	var next <-chan time.Time
	end := func() {
		current.finish(ctx, b)
		b.forget(current.job.run)
		release.End()
		current, next = nil, nil
	}
	for ctx.Err() == nil {
		albums := b.albums
		var stopped <-chan struct{}
		if current != nil {
			albums = nil
			stopped = current.ctx.Done()
		}
		var wake <-chan time.Time
		if len(delayed) > 0 {
			wake = time.After(time.Until(delayed[0].at))
		}
		select {
		case <-ctx.Done():
			return
		case j := <-b.queue:
			run(j)
		case <-wake:
			j := delayed[0].job
			delayed = slices.Delete(delayed, 0, 1)
			run(j)
		case j := <-albums:
			current = b.openAlbum(ctx, j)
			if current != nil {
				next = time.After(current.interval())
			} else {
				b.forget(j.run)
				release.End()
			}
		case <-stopped:
			if ctx.Err() != nil {
				return
			}
			end()
		case <-next:
			next = nil
			if len(current.ids) == 0 {
				end()
				continue
			}
			delay := current.step(current.ctx, b)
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
	a := &album{job: j}
	a.ctx, a.cancel = context.WithCancel(parent)
	if j.run != nil {
		context.AfterFunc(j.run.ctx, a.cancel)
	}
	err := b.sources.Do(a.ctx, time.Minute, func(ctx context.Context, c *youtube.Client) error {
		var err error
		a.ids, err = b.playlist(ctx, c, j.list)
		return err
	}, func(context.Context) error { return youtube.ErrLimited })
	if a.ctx.Err() != nil {
		return nil
	}
	switch {
	case youtube.IsLimited(err):
		b.notice(parent, j, "YouTube ограничил запросы. Попробуйте отправить ссылку через минуту.")
	case errors.Is(err, music.ErrBusy):
		b.notice(parent, j, "Сейчас загружаются другие треки. Отправьте ссылку позже.")
	case err != nil || len(a.ids) == 0:
		b.notice(parent, j, "Не удалось открыть плейлист. Проверьте ссылку и доступ к нему.")
	default:
		text := fmt.Sprintf("Треков в плейлисте — %d. Отправлю каждый отдельным файлом.", len(a.ids))
		if len(a.ids) > maxPlaylist {
			text = fmt.Sprintf("Треков в плейлисте — %d. Отправлю первые %d отдельными файлами.", len(a.ids), maxPlaylist)
			a.ids = slices.Clone(a.ids[:maxPlaylist])
		}
		ctx, cancel := context.WithTimeout(parent, 8*time.Second)
		defer cancel()
		a.message = b.announce(ctx, j, text)
		return a
	}
	a.cancel()
	return nil
}

func (b *Bot) notice(parent context.Context, j job, message string) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	b.reply(ctx, j, message)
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
	keep := false
	defer func() {
		if !keep {
			a.progress.clear()
		}
	}()
	err := b.send(parent, j)
	if err != nil && parent.Err() != nil {
		return 0
	}
	var limited *tg.TooManyRequestsError
	switch {
	case err == nil:
		a.sent++
	case errors.Is(err, tooLarge):
		a.large++
	case chatBlocked(err):
		a.blocked = true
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
	a.progress.clear()
	stopped := a.ctx.Err() != nil
	a.cancel()
	if a.message != 0 {
		editCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		_, _ = b.api.EditMessageReplyMarkup(editCtx, &tg.EditMessageReplyMarkupParams{ChatID: a.job.chat, MessageID: a.message})
		cancel()
	}
	text := fmt.Sprintf("Отправлено — %d. Слишком большие файлы — %d. Другие пропуски — %d.", a.sent, a.large, a.skipped)
	if a.blocked {
		text = blockedMessage + "\n" + text
	}
	if stopped {
		text = "Плейлист остановлен.\n" + text
	}
	b.notice(ctx, a.job, text)
}
