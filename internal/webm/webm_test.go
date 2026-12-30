package webm

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

// el собирает элемент с размером в один байт.
func el(id []byte, body ...byte) []byte {
	return append(append(bytes.Clone(id), 0x80|byte(len(body))), body...)
}

var (
	segment = []byte{0x18, 0x53, 0x80, 0x67, 0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	cluster = []byte{0x1F, 0x43, 0xB6, 0x75, 0xFF}
	opus20  = []byte{0xFC, 1, 2, 3} // CELT, 20 мс, один кадр
)

func block(id byte, flags byte, p []byte) []byte {
	return el([]byte{id}, append([]byte{0x81, 0, 0, flags}, p...)...)
}

func stream(codec string, parts ...[]byte) []byte {
	entry := el([]byte{0xAE}, el([]byte{0x86}, []byte(codec)...)...)
	s := append(bytes.Clone(segment), el([]byte{0x16, 0x54, 0xAE, 0x6B}, entry...)...)
	s = append(s, cluster...)
	for _, p := range parts {
		s = append(s, p...)
	}
	return s
}

func TestNext(t *testing.T) {
	data := stream("A_OPUS",
		el([]byte{0xE7}, 0), // время кластера, пропускаем
		block(0xA3, 0x80, opus20),
		el([]byte{0xA0}, block(0xA1, 0, opus20)...),
	)
	r := NewReader(bytes.NewReader(data))
	for i := range 2 {
		p, err := r.Next()
		if err != nil || !bytes.Equal(p, opus20) {
			t.Fatalf("пакет %d: %v, %v", i, p, err)
		}
	}
	if _, err := r.Next(); err != io.EOF {
		t.Fatalf("ждали io.EOF, получили %v", err)
	}
}

func TestNextErrors(t *testing.T) {
	good := stream("A_OPUS", block(0xA3, 0, opus20))
	tests := []struct {
		name string
		data []byte
		want error
	}{
		{"другой кодек", stream("A_VORBIS", block(0xA3, 0, opus20)), ErrNotOpus},
		{"кадр 10 мс", stream("A_OPUS", block(0xA3, 0, []byte{0xF4, 1})), ErrNotOpus},
		{"обрыв", good[:len(good)-2], io.ErrUnexpectedEOF},
		{"lacing", stream("A_OPUS", block(0xA3, 0x02, opus20)), nil},
		{"пустой блок", stream("A_OPUS", block(0xA3, 0, nil)), nil},
		{"мусор", []byte{0x00, 0x00}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewReader(bytes.NewReader(tt.data)).Next()
			if err == nil || err == io.EOF {
				t.Fatalf("ждали ошибку, получили %v", err)
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Fatalf("ждали %v, получили %v", tt.want, err)
			}
		})
	}
}

func FuzzNext(f *testing.F) {
	f.Add(stream("A_OPUS", block(0xA3, 0, opus20)))
	f.Fuzz(func(t *testing.T, data []byte) {
		r := NewReader(bytes.NewReader(data))
		for {
			if _, err := r.Next(); err != nil {
				return
			}
		}
	})
}
