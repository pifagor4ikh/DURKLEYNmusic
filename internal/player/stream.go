// Package player отдаёт Discord готовые кадры Opus с небольшим запасом.
package player

import (
	"context"
	"io"
	"sync"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/webm"
)

// 30 секунд по 20 мс: хватает, чтобы без пауз в звуке докачать кусок или получить новую ссылку.
const bufferedFrames = 1500

// Дополнительный предел для крупных пакетов Opus.
const bufferedBytes = 1 << 20

// Stream читает WebM в фоне. Подходит как voice.OpusFrameProvider.
type Stream struct {
	mu     sync.Mutex
	space  *sync.Cond
	bytes  int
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
	s.space = sync.NewCond(&s.mu)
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
		s.mu.Lock()
		for ctx.Err() == nil && (s.bytes+cap(frame) > bufferedBytes || len(s.frames) == bufferedFrames) {
			s.space.Wait()
		}
		if ctx.Err() != nil {
			s.mu.Unlock()
			return
		}
		s.bytes += cap(frame)
		s.frames <- frame
		s.mu.Unlock()
	}
}

// Done закрывается при остановке провайдера голосовым соединением.
func (s *Stream) Done() <-chan struct{} { return s.done }

// ProvideOpusFrame не ждёт сеть: если кадра ещё нет, Discord получит тишину.
func (s *Stream) ProvideOpusFrame() ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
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
		s.bytes -= cap(frame)
		s.space.Signal()
		return frame, nil
	default:
		return nil, nil
	}
}

// Close останавливает загрузку.
func (s *Stream) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.once.Do(func() {})
	s.cancel()
	for len(s.frames) > 0 {
		<-s.frames
	}
	s.bytes = 0
	s.space.Signal()
}
