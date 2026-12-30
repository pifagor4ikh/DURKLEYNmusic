package telegram

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	maxAudioSize  = 50 << 20
	maxSourceSize = 512 << 20
	tempPrefix    = "durkleyn-telegram-"
)

func audioExtension(j job) string {
	if scID.MatchString(j.id) {
		return ".mp3"
	}
	return ".m4a"
}

// Состояние одной отправки живёт до конца трека, включая паузу Telegram.
type delivery struct {
	cached []string
	next   int
	dir    string
	parts  []partFile
	ids    []string
}

type partFile struct {
	path, title, performer string
	size                   int64
	duration               int
}

func (d *delivery) clear() {
	if d.dir != "" {
		os.RemoveAll(d.dir)
	}
	*d = delivery{}
}

func sendParts(ctx context.Context, endpoint string, j job) (string, error) {
	d := j.delivery
	for len(d.ids) < len(d.parts) {
		part := d.parts[len(d.ids)]
		f, err := os.Open(part.path)
		if err != nil {
			return "", err
		}
		id, err := upload(ctx, endpoint, j, audio{title: part.title, performer: part.performer, duration: part.duration, size: part.size, data: f})
		f.Close()
		if err != nil {
			return "", err
		}
		d.ids = append(d.ids, id)
		os.Remove(part.path)
	}
	return strings.Join(d.ids, "\n"), nil
}

// prepare сохраняет звук на диск, чтобы повторить отправку без новой загрузки.
func (d *delivery) prepare(ctx context.Context, j job, a audio) error {
	if a.size > maxAudioSize {
		return d.split(ctx, j, a)
	}
	if err := d.mkdir(); err != nil {
		return err
	}
	path := filepath.Join(d.dir, "audio"+audioExtension(j))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(a.data, a.size))
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if n != a.size {
		return io.ErrUnexpectedEOF
	}
	d.parts = []partFile{{path: path, title: a.title, performer: a.performer, size: n, duration: a.duration}}
	return nil
}

func (d *delivery) mkdir() error {
	if err := os.MkdirAll(".tmp", 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(".tmp", tempPrefix+"*")
	d.dir = dir
	return err
}

func (d *delivery) split(ctx context.Context, j job, a audio) error {
	if a.size > maxSourceSize || a.duration <= 0 {
		return tooLarge
	}
	if err := d.mkdir(); err != nil {
		return err
	}
	dir := d.dir

	// Оставляем запас на колебания битрейта и заголовки контейнера.
	count := (a.size + (40 << 20) - 1) / (40 << 20)
	seconds := max(1, (a.duration+int(count)-1)/int(count))
	input := &io.LimitedReader{R: a.data, N: a.size}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error", "-xerror",
		"-protocol_whitelist", "pipe", "-i", "pipe:0", "-map", "0:a:0", "-c:a", "copy",
		"-f", "segment", "-segment_time", strconv.Itoa(seconds), "-reset_timestamps", "1", filepath.Join(dir, "%06d"+audioExtension(j)))
	cmd.Stdin = input

	if err := cmd.Run(); err != nil {
		return err
	}
	if input.N != 0 {
		return io.ErrUnexpectedEOF
	}

	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return io.ErrUnexpectedEOF
	}

	for i, file := range files {
		info, err := file.Info()
		if err != nil {
			return err
		}
		if info.Size() > maxAudioSize {
			return tooLarge
		}
		if info.Size() == 0 {
			return io.ErrUnexpectedEOF
		}
		d.parts = append(d.parts, partFile{
			path:      filepath.Join(dir, file.Name()),
			title:     fmt.Sprintf("%s · %d/%d", a.title, i+1, len(files)),
			performer: a.performer, size: info.Size(),
		})
	}

	return nil
}
