package music

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

func (f *boundedFile) convert(ctx context.Context, src io.Reader, bitrate int, title string, duration time.Duration) (metadata, error) {
	if err := f.reset(); err != nil {
		return metadata{}, err
	}
	rate := "64k"
	if bitrate > 64000 {
		rate = "128k"
	}
	if err := transcode(ctx, src, f, nil, "-c:a", "libopus", "-b:a", rate, "-frame_duration", "20", "-f", "webm"); err != nil {
		return metadata{}, err
	}
	return f.check(ctx, title, duration)
}

// Сохраняем только конец вывода, в журнал его не пишем.
type diagnostics []byte

func (d *diagnostics) Write(p []byte) (int, error) {
	const size = 4096
	n := len(p)
	if n >= size {
		*d = append((*d)[:0], p[n-size:]...)
	} else {
		if len(*d)+n > size {
			*d = (*d)[len(*d)+n-size:]
		}
		*d = append(*d, p...)
	}
	return n, nil
}

// SoundCloudMP3 пишет звук в ограниченный по размеру файл для отправки в Telegram.
func SoundCloudMP3(ctx context.Context, v Candidate, file *os.File, limit int64) (int64, error) {
	var progress diagnostics
	out := &boundedFile{file: file, limit: limit}
	src, err := v.open(ctx)
	if err != nil {
		return 0, err
	}
	defer src.Close()
	err = transcode(ctx, src, out, &progress, "-progress", "pipe:2", "-c:a", "libmp3lame", "-b:a", "128k", "-f", "mp3")
	if err != nil {
		return 0, err
	}
	key := []byte("out_time_us=")
	i := bytes.LastIndex(progress, key)
	if i < 0 {
		return 0, youtube.ErrNotFound
	}
	tail := progress[i+len(key):]
	us, _, _ := bytes.Cut(tail, []byte("\n"))
	duration, err := strconv.ParseInt(strings.TrimSpace(string(us)), 10, 64)
	if err != nil || duration <= 0 || float64(duration)/1e6+2 < v.Duration {
		return 0, youtube.ErrNotFound
	}
	size, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}
	_, err = file.Seek(0, io.SeekStart)
	return size, err
}

func transcode(ctx context.Context, src io.Reader, w io.Writer, progress io.Writer, options ...string) error {
	args := []string{"-nostdin", "-loglevel", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0", "-vn"}
	cmd := exec.CommandContext(ctx, "ffmpeg", append(append(args, options...), "pipe:1")...)
	cmd.Stderr, cmd.Stdout = progress, w
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	_, copyErr := io.Copy(stdin, src)
	stdin.Close()
	return errors.Join(copyErr, cmd.Wait())
}
