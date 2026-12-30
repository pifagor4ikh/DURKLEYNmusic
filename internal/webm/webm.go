// Package webm достаёт пакеты Opus из потока WebM, не загружая его целиком.
package webm

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

const (
	idSegment     = 0x18538067
	idTracks      = 0x1654AE6B
	idTrackEntry  = 0xAE
	idCodecID     = 0x86
	idCluster     = 0x1F43B675
	idBlockGroup  = 0xA0
	idBlock       = 0xA1
	idSimpleBlock = 0xA3

	maxPacketSize = 64 << 10
)

// ErrNotOpus — в потоке не Opus или кадры не по 20 мс, которые ждёт Discord.
var ErrNotOpus = errors.New("webm: нужен Opus с кадрами по 20 мс")

// Reader читает пакеты по одному.
type Reader struct {
	r *bufio.Reader
}

func NewReader(r io.Reader) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, 16<<10)}
}

// Next возвращает следующий пакет Opus или io.EOF в конце потока.
func (r *Reader) Next() ([]byte, error) {
	for {
		id, err := r.readID()
		if err != nil {
			return nil, err
		}
		size, unknown, err := r.readSize()
		if err != nil {
			return nil, noEOF(err)
		}

		switch id {
		case idSegment, idTracks, idTrackEntry, idCluster, idBlockGroup:
			// Заходим внутрь: следующий элемент будет вложенным.
			continue
		}
		if unknown {
			return nil, fmt.Errorf("webm: у элемента %#x неизвестный размер", id)
		}

		switch id {
		case idCodecID:
			codec, err := r.readBytes(size)
			if err != nil {
				return nil, err
			}
			if string(codec) != "A_OPUS" {
				return nil, ErrNotOpus
			}
		case idSimpleBlock, idBlock:
			block, err := r.readBytes(size)
			if err != nil {
				return nil, err
			}
			return packet(block)
		default:
			if _, err := io.CopyN(io.Discard, r.r, size); err != nil {
				return nil, noEOF(err)
			}
		}
	}
}

// packet убирает заголовок блока: номер дорожки, время и флаги.
func packet(block []byte) ([]byte, error) {
	if len(block) == 0 || block[0] == 0 {
		return nil, errors.New("webm: повреждённый блок")
	}
	header := vintLen(block[0]) + 3
	if len(block) <= header {
		return nil, errors.New("webm: пустой блок")
	}
	if block[header-1]&0x06 != 0 {
		return nil, errors.New("webm: несколько пакетов в одном блоке не поддерживаются")
	}
	p := block[header:]
	if !is20ms(p) {
		return nil, ErrNotOpus
	}
	return p, nil
}

// is20ms считает длительность пакета по его заголовку (RFC 6716, раздел 3.1).
func is20ms(p []byte) bool {
	config := p[0] >> 3
	var frame int // в десятых долях миллисекунды
	switch {
	case config < 12:
		frame = [4]int{100, 200, 400, 600}[config&3]
	case config < 16:
		frame = [2]int{100, 200}[config&1]
	default:
		frame = [4]int{25, 50, 100, 200}[config&3]
	}

	count := 1
	switch p[0] & 3 {
	case 1, 2:
		count = 2
	case 3:
		if len(p) < 2 {
			return false
		}
		count = int(p[1] & 0x3F)
	}
	return frame*count == 200
}

func (r *Reader) readID() (uint32, error) {
	first, err := r.r.ReadByte()
	if err != nil {
		return 0, err
	}
	n := vintLen(first)
	if n > 4 {
		return 0, errors.New("webm: повреждённый поток")
	}
	id := uint32(first)
	for range n - 1 {
		b, err := r.r.ReadByte()
		if err != nil {
			return 0, noEOF(err)
		}
		id = id<<8 | uint32(b)
	}
	return id, nil
}

func (r *Reader) readSize() (size int64, unknown bool, err error) {
	first, err := r.r.ReadByte()
	if err != nil {
		return 0, false, err
	}
	n := vintLen(first)
	if n > 8 {
		return 0, false, errors.New("webm: повреждённый поток")
	}
	size = int64(first) & (1<<(8-n) - 1)
	for range n - 1 {
		b, err := r.r.ReadByte()
		if err != nil {
			return 0, false, err
		}
		size = size<<8 | int64(b)
	}
	return size, size == 1<<(7*n)-1, nil
}

func (r *Reader) readBytes(size int64) ([]byte, error) {
	if size > maxPacketSize {
		return nil, errors.New("webm: слишком большой блок")
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(r.r, b); err != nil {
		return nil, noEOF(err)
	}
	return b, nil
}

// vintLen возвращает длину числа переменной длины по первому байту.
func vintLen(first byte) int {
	n := 1
	for mask := byte(0x80); mask != 0 && first&mask == 0; mask >>= 1 {
		n++
	}
	return n
}

// noEOF отличает обрыв посреди элемента от нормального конца потока.
func noEOF(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}
