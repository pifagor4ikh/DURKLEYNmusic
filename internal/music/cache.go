// Package music загружает треки по очереди и хранит готовые записи на диске.
package music

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

// Метаданные и звук публикуются одним переименованием.
const headerSize = 4096

var errSize = errors.New("трек не помещается в кэш")

type metadata struct {
	Title    string
	Duration time.Duration
	Size     int64
}

type Track struct {
	metadata
	*os.File
}

type download func(context.Context, string, bool, int, *boundedFile) (metadata, error)

type Library struct {
	dir   string
	limit int64
	slot  chan struct{}
	fetch download
}

func New(dir string, limit int64) (*Library, error) {
	if limit <= headerSize {
		return nil, errSize
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	l := &Library{dir, limit, make(chan struct{}, 1), (&sources{yt: youtube.New()}).fetch}
	if err := l.trim(0); err != nil {
		return nil, err
	}
	return l, nil
}

// Track возвращает открытый файл с позицией в начале WebM. Вызывающий закрывает его.
func (l *Library) Track(ctx context.Context, raw string, bitrate int) (*Track, error) {
	q, link, err := youtube.Query(raw)
	if err != nil {
		return nil, err
	}
	key := q
	if !link {
		key = strings.ToLower(q)
	}
	path := filepath.Join(l.dir, fmt.Sprintf("%x.track", sha256.Sum256([]byte(fmt.Sprintf("%t/%s", bitrate > 64000, key)))))
	if t, err := cached(path); err == nil {
		return t, nil
	}
	// Повторная проверка после ожидания исключает повторную загрузку.
	select {
	case l.slot <- struct{}{}:
		defer func() { <-l.slot }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t, err := cached(path); err == nil {
		return t, nil
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	f, err := os.CreateTemp(l.dir, "download-*.part")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	output := &boundedFile{file: f, limit: l.limit}
	m, err := l.fetch(ctx, q, link, bitrate, output)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	m.Size = end - headerSize
	header, err := json.Marshal(m)
	if err != nil || len(header) > headerSize || m.Size <= 0 {
		return nil, errors.New("неверная запись кэша")
	}
	if _, err = f.WriteAt(header, 0); err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	if err = l.trim(end); err != nil {
		return nil, err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return nil, err
	}
	return cached(path)
}

type boundedFile struct {
	file  *os.File
	limit int64
}

func (f *boundedFile) Write(p []byte) (int, error) {
	pos, err := f.file.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	if pos+int64(len(p)) > f.limit {
		return 0, errSize
	}
	return f.file.Write(p)
}

func cached(path string) (*Track, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	t := &Track{File: f}
	info, err := f.Stat()
	if err != nil || json.NewDecoder(io.LimitReader(f, headerSize)).Decode(&t.metadata) != nil || t.Size <= 0 || info.Size() != headerSize+t.Size {
		f.Close()
		return nil, errors.New("повреждённая запись кэша")
	}
	if _, err = f.Seek(headerSize, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	return t, nil
}

func (l *Library) trim(extra int64) error {
	if extra > l.limit {
		return errSize
	}
	startup := extra == 0
	entries, err := os.ReadDir(l.dir)
	if err != nil {
		return err
	}
	var files []os.FileInfo
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if startup && strings.HasPrefix(e.Name(), "download-") && strings.HasSuffix(e.Name(), ".part") {
			if err := os.Remove(filepath.Join(l.dir, e.Name())); err != nil {
				return err
			}
			continue
		}
		if len(e.Name()) != 64+len(".track") || !strings.HasSuffix(e.Name(), ".track") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		files = append(files, info)
		extra += info.Size()
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	for _, f := range files {
		if extra <= l.limit {
			return nil
		}
		if os.Remove(filepath.Join(l.dir, f.Name())) == nil {
			extra -= f.Size()
		}
	}
	if extra > l.limit {
		return errSize
	}
	return nil
}
