package player

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"
)

// Кластер неизвестного размера и блок с одним кадром Opus на 20 мс.
var (
	cluster = []byte{0x1F, 0x43, 0xB6, 0x75, 0xFF}
	block   = []byte{0xA3, 0x86, 0x81, 0, 0, 0x80, 0xFC, 1}
)

func start(data []byte) (*Stream, chan error) {
	end := make(chan error, 2)
	s := New(func(context.Context) io.Reader { return bytes.NewReader(data) }, func(err error) { end <- err })
	return s, end
}

func play(t *testing.T, s *Stream) (frames int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		frame, err := s.ProvideOpusFrame()
		if err == io.EOF {
			return frames
		}
		if len(frame) > 0 {
			frames++
		}
	}
	t.Fatal("поток не закончился")
	return 0
}

func TestStreamPlaysToEnd(t *testing.T) {
	const want = bufferedFrames + 100
	s, end := start(append(bytes.Clone(cluster), bytes.Repeat(block, want)...))
	if got := play(t, s); got != want {
		t.Fatalf("кадров %d, ждали %d", got, want)
	}
	s.ProvideOpusFrame() // повторный вызов не должен сообщить о конце ещё раз
	if err := <-end; err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond)
	if len(end) != 0 {
		t.Fatal("onEnd вызван дважды")
	}
}

func TestStreamReportsError(t *testing.T) {
	data := append(bytes.Clone(cluster), block...)
	s, end := start(data[:len(data)-1])
	play(t, s)
	if err := <-end; err != io.ErrUnexpectedEOF {
		t.Fatalf("получили %v", err)
	}
}

func TestStreamCloseIsSilent(t *testing.T) {
	s, end := start(append(bytes.Clone(cluster), bytes.Repeat(block, bufferedFrames*2)...))
	s.Close()
	if n := play(t, s); n != 0 {
		t.Fatalf("после остановки выдано кадров: %d", n)
	}
	time.Sleep(20 * time.Millisecond)
	if len(end) != 0 {
		t.Fatal("onEnd вызван после Close")
	}
}

func TestLargeFrames(t *testing.T) {
	const size = 64 << 10
	big := make([]byte, size+4)
	copy(big, []byte{0xa3, 0x21, 0, 0, 0x81, 0, 0, 0x80, 0xfc})
	const limit = bufferedBytes / size
	s, _ := start(append(bytes.Clone(cluster), bytes.Repeat(big, limit+4)...))
	defer s.Close()
	for range 2 {
		deadline := time.Now().Add(2 * time.Second)
		for len(s.frames) < limit && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if n := len(s.frames); n != limit {
			t.Fatal(n)
		}
		if frame, _ := s.ProvideOpusFrame(); len(frame) != size-4 {
			t.Fatal(len(frame))
		}
	}
	s.Close()
	select {
	case _, ok := <-s.frames:
		if ok {
			t.Fatal("в буфере остались кадры")
		}
	case <-time.After(time.Second):
		t.Fatal("чтение не остановилось")
	}
}
