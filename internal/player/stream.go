// Package player отдаёт Discord готовые кадры Opus с небольшим запасом.
package player

import (
	"context"
	"io"
	"sync"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/webm"
)

// 30 секунд по 20 мс: хватает, чтобы без пауз в звуке докачать кусок или получить новую ссылку.
// В памяти это около 250 КБ.
const bufferedFrames = 1500

// Stream читает WebM в фоне. Подходит как voice.OpusFrameProvider.
type Stream struct {
	frames chan []byte
	done   <-chan struct{}
	cancel context.CancelFunc
	onEnd  func(error)
	once   sync.Once
	err    error // читать только после закрытия frames
}

// New запускает чтение. open получает контекст, который отменяется в Close.
// onEnd вызывается один раз, когда трек доиграл или оборвался, но не после Close.
func New(open func(context.Context) io.Reader, onEnd func(error)) *Stream {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Stream{
		frames: make(chan []byte, bufferedFrames),
		done:   ctx.Done(),
		cancel: cancel,
		onEnd:  onEnd,
	}
	r := open(ctx)
	go func() {
		if closer, ok := r.(io.Closer); ok {
			defer closer.Close()
		}
		s.read(ctx, webm.NewReader(r))
	}()
	return s
}

func (s *Stream) read(ctx context.Context, r *webm.Reader) {
	defer close(s.frames)
	for {
		frame, err := r.Next()
		if err != nil {
			if err != io.EOF {
				s.err = err
			}
			return
		}
		select {
		case s.frames <- frame:
		case <-ctx.Done():
			s.err = ctx.Err()
			return
		}
	}
}

// ProvideOpusFrame не ждёт сеть: если кадра ещё нет, Discord получит тишину.
func (s *Stream) ProvideOpusFrame() ([]byte, error) {
	// При пропуске трека в буфере может оставаться до 30 секунд звука.
	select {
	case <-s.done:
		return nil, io.EOF
	default:
	}
	select {
	case frame, ok := <-s.frames:
		if !ok {
			s.once.Do(func() { go s.onEnd(s.err) })
			return nil, io.EOF
		}
		return frame, nil
	default:
		return nil, nil
	}
}

// Close останавливает загрузку.
func (s *Stream) Close() {
	s.once.Do(func() {})
	s.cancel()
}
