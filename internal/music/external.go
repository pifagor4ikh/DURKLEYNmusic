package music

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type candidate struct {
	Title    string
	Duration float64
	URL      string `json:"webpage_url"`
	Format   string `json:"format_id"`
	Live     bool   `json:"is_live"`
}

func pick(r io.Reader, sc bool) (candidate, error) {
	dec := json.NewDecoder(io.LimitReader(r, 128<<10))
	for {
		var v candidate
		if err := dec.Decode(&v); err != nil {
			if err == io.EOF {
				return candidate{}, youtube.ErrNotFound
			}
			return candidate{}, err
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

func external(ctx context.Context, target string, sc bool, bitrate int, out *boundedFile) (metadata, error) {
	format := "bestaudio/best"
	if sc {
		format = "bestaudio[format_id!*=preview]"
	}
	lookup, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := dlp(lookup, format, "--ignore-errors", "--simulate", "--print", "%(.{title,duration,webpage_url,format_id,is_live})j", "--", target)
	results, err := cmd.StdoutPipe()
	if err != nil {
		return metadata{}, err
	}
	if err = cmd.Start(); err != nil {
		return metadata{}, err
	}
	v, err := pick(results, sc)
	cancel()
	_ = results.Close()
	_ = cmd.Wait()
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
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	src := dlp(ctx, format, "-o", "-", "--", link)
	audio, err := src.StdoutPipe()
	if err != nil {
		return err
	}
	defer audio.Close()
	rate := "64k"
	if bitrate > 64000 {
		rate = "128k"
	}
	dst := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0", "-vn", "-c:a", "libopus", "-b:a", rate, "-frame_duration", "20", "-f", "webm", "pipe:1")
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
	return errors.Join(err, src.Wait())
}
