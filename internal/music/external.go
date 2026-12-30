package music

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type Candidate struct {
	Title    string
	Duration float64
	URL      string `json:"webpage_url"`
	Format   string `json:"format_id"`
	Live     bool   `json:"is_live"`
}

func pick(r io.Reader, sc bool) (Candidate, error) {
	dec := json.NewDecoder(io.LimitReader(r, 128<<10))
	for {
		var v Candidate
		if err := dec.Decode(&v); err != nil {
			if err == io.EOF {
				return Candidate{}, youtube.ErrNotFound
			}
			return Candidate{}, err
		}
		if v.Live || v.Duration <= 0 || v.Title == "" || v.Format == "" || strings.Contains(strings.ToLower(v.Format), "preview") {
			continue
		}
		if sc {
			u, err := url.Parse(v.URL)
			if err != nil || u.Scheme != "https" || u.Host != "soundcloud.com" || u.User != nil {
				continue
			}
		} else if _, ok, err := youtube.Query(v.URL); err != nil || !ok {
			continue
		}
		return v, nil
	}
}

func dlp(ctx context.Context, format string, args ...string) *exec.Cmd {
	base := []string{"--ignore-config", "--no-cache-dir", "--no-playlist", "--no-progress", "--retries", "0", "--fragment-retries", "0", "--extractor-retries", "0", "--abort-on-unavailable-fragments", "-f", format}
	return exec.CommandContext(ctx, "yt-dlp", append(base, args...)...)
}

const scFormat = "bestaudio[format_id!*=preview]"

func SearchSoundCloud(ctx context.Context, q string) (Candidate, error) {
	return lookupTrack(ctx, "scsearch5:"+q, scFormat, true)
}

func lookupTrack(ctx context.Context, target, format string, sc bool) (Candidate, error) {

	lookup, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := dlp(lookup, format, "--ignore-errors", "--simulate", "--print", "%(.{title,duration,webpage_url,format_id,is_live})j", "--", target)
	var diagnostic diagnostics
	cmd.Stderr = &diagnostic
	results, err := cmd.StdoutPipe()
	if err != nil {
		return Candidate{}, err
	}
	if err = cmd.Start(); err != nil {
		return Candidate{}, err
	}
	v, err := pick(results, sc)
	cancel()
	_ = results.Close()
	_ = cmd.Wait()
	if !sc && diagnostic.limited() {
		return Candidate{}, youtube.ErrLimited
	}
	return v, err
}

func external(ctx context.Context, target string, sc bool, bitrate int, out *boundedFile) (metadata, error) {
	format := "bestaudio/best"
	if sc {
		format = scFormat
	}
	v, err := lookupTrack(ctx, target, format, sc)
	if err != nil {
		return metadata{}, err
	}
	m := metadata{Title: v.Title, Duration: time.Duration(v.Duration * float64(time.Second))}
	if err = out.reset(); err != nil {
		return m, err
	}
	if err = convert(ctx, v.URL, format, bitrate, out); err != nil {
		return m, err
	}
	checked, err := out.check(ctx, m.Title, m.Duration)
	if err != nil {
		return m, err
	}
	return checked, nil
}

// Между процессами идёт поток, исходный файл на диск не записываем.
func convert(ctx context.Context, link, format string, bitrate int, w io.Writer) error {
	rate := "64k"
	if bitrate > 64000 {
		rate = "128k"
	}
	return transcode(ctx, link, format, w, nil, "-c:a", "libopus", "-b:a", rate, "-frame_duration", "20", "-f", "webm")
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

func (d diagnostics) limited() bool {
	msg := strings.ToLower(string(d))
	return strings.Contains(msg, "http error 429") || strings.Contains(msg, "too many requests") || strings.Contains(msg, "not a bot") || strings.Contains(msg, "rate-limited")
}

// SoundCloudMP3 пишет звук в ограниченный по размеру файл для отправки в Telegram.
func SoundCloudMP3(ctx context.Context, v Candidate, file *os.File, limit int64) (int64, error) {
	var progress diagnostics
	out := &boundedFile{file: file, limit: limit}
	err := transcode(ctx, v.URL, scFormat, out, &progress, "-progress", "pipe:2", "-c:a", "libmp3lame", "-b:a", "128k", "-f", "mp3")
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

func transcode(ctx context.Context, link, format string, w io.Writer, progress io.Writer, options ...string) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	src := dlp(ctx, format, "-o", "-", "--", link)
	audio, err := src.StdoutPipe()
	if err != nil {
		return err
	}
	defer audio.Close()
	var diagnostic diagnostics
	src.Stderr = &diagnostic
	args := []string{"-nostdin", "-loglevel", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0", "-vn"}
	dst := exec.CommandContext(ctx, "ffmpeg", append(append(args, options...), "pipe:1")...)
	dst.Stderr = progress
	dst.Stdin = audio
	dst.Stdout = w
	if err = src.Start(); err != nil {
		return err
	}
	err = dst.Run()
	if err != nil {
		cancel()
	}
	audio.Close()
	err = errors.Join(err, src.Wait())
	if format != scFormat && diagnostic.limited() {
		return youtube.ErrLimited
	}
	return err
}
