package music

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

const UserLimitMessage = "Слишком много запросов. Попробуйте через минуту."

type UserLimits struct {
	mu    sync.Mutex
	users map[uint64][]time.Time
	sweep time.Time
}

func (l *UserLimits) Allow(id uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.allow(id, time.Now())
}

func (l *UserLimits) allow(id uint64, now time.Time) bool {
	cutoff := now.Add(-time.Minute)
	if l.users == nil {
		l.users = make(map[uint64][]time.Time)
	}
	if !now.Before(l.sweep) {
		for k, times := range l.users {
			if !times[len(times)-1].After(cutoff) {
				delete(l.users, k)
			}
		}
		l.sweep = now.Add(time.Minute)
	}
	times := l.users[id]
	for len(times) > 0 && !times[0].After(cutoff) {
		times = times[1:]
	}
	if len(times) >= 10 {
		return false
	}
	l.users[id] = append(times, now)
	return true
}

// ErrBusy означает, что очередь загрузок не освободилась вовремя.
var ErrBusy = errors.New("загрузки заняты")

const (
	// Discord принимает ответ на команду 15 минут. Два ожидания и загрузка должны уложиться в этот срок.
	waitTimeout = 5 * time.Minute
	loadTimeout = 3 * time.Minute
)

func acquire(ctx context.Context, slot chan struct{}) error {
	wait, cancel := context.WithTimeout(ctx, waitTimeout)
	defer cancel()
	select {
	case slot <- struct{}{}:
	case <-wait.Done():
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrBusy
	}
	if ctx.Err() != nil {
		<-slot
		return ctx.Err()
	}
	return nil
}

// Sources последовательно обслуживает оба бота. Состояние паузы меняется только внутри Do.
type Sources struct {
	slot    chan struct{}
	yt      *youtube.Client
	cookies string
	until   time.Time
	pending bool
	tried   bool
}

func NewSources(path string) *Sources {
	return &Sources{slot: make(chan struct{}, 1), yt: youtube.New(), cookies: path}
}

// Do вызывает SoundCloud при лимите YouTube. Для уже выбранного трека
// SoundCloud передайте nil вместо primary. Срок timeout отсчитывается
// после ожидания очереди и действует для контекста, который получают функции.
func (s *Sources) Do(ctx context.Context, timeout time.Duration, primary func(context.Context, *youtube.Client) error, soundCloud func(context.Context) error) error {
	if err := acquire(ctx, s.slot); err != nil {
		return err
	}
	defer func() { <-s.slot }()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	paused := time.Now().Before(s.until)
	if primary == nil && !paused {
		return soundCloud(ctx)
	}
	if !paused {
		client := s.yt
		probe := s.pending
		s.tried = probe
		s.pending = false
		if probe {
			var loadErr error
			client, loadErr = youtube.WithCookies(s.cookies)
			if loadErr != nil {
				slog.Warn("Куки YouTube отключены для этого запроса", "err", loadErr)
				client = s.yt
			}
		}
		err := primary(ctx, client)
		if !youtube.IsLimited(err) {
			return err
		}
		s.until = time.Now().Add(time.Minute)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if fallbackErr := soundCloud(ctx); fallbackErr != nil {
		if !s.tried && ctx.Err() == nil && s.cookies != "" {
			s.pending = true
		}
		return errors.Join(youtube.ErrLimited, fallbackErr)
	}
	return nil
}
