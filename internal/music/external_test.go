package music

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestSoundCloudFormats(t *testing.T) {
	const lines = `{"title":"отрывок","duration":30,"webpage_url":"https://soundcloud.com/a/b","format_id":"http_mp3_preview"}
 {"title":"подмена","duration":90,"webpage_url":"https://example.com/a/b","format_id":"http_mp3"}
 {"title":"запись","duration":90,"webpage_url":"https://soundcloud.com/a/b","format_id":"http_mp3"}`
	v, err := pick(strings.NewReader(lines), true)
	if err != nil || v.Title != "запись" {
		t.Fatal(v, err)
	}
}

// Оба процесса работают только с локальной записью тишины.
func TestLocalConversion(t *testing.T) {
	for _, name := range []string{"ffmpeg", "yt-dlp"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skip(name)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "ffmpeg", "-f", "lavfi", "-i", "anullsrc", "-t", "3", "-f", "mp3", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		http.ServeContent(w, r, "test.mp3", time.Time{}, bytes.NewReader(data))
	}))
	defer server.Close()
	f, err := os.CreateTemp(t.TempDir(), "mp3-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	v := Candidate{URL: server.URL + "/test.mp3", Duration: 3}
	size, err := SoundCloudMP3(ctx, v, f, 1<<20)
	if err != nil || size < 1000 {
		t.Fatal(size, err)
	}
	if pos, err := f.Seek(0, 1); pos != 0 || err != nil {
		t.Fatal(pos, err)
	}
	l := library(t, 1<<20)
	l.fetch = func(ctx context.Context, _ string, _ bool, n int, f *boundedFile) (metadata, error) {
		if err := f.reset(); err != nil {
			return metadata{}, err
		}
		if err := convert(ctx, server.URL+"/test.mp3", "bestaudio/best", n, f); err != nil {
			return metadata{}, err
		}
		return f.check(ctx, "тишина", 3*time.Second)
	}
	track, err := l.Track(ctx, "тишина", 64000)
	if err != nil {
		t.Fatal(err)
	}
	defer track.Close()
	if track.Duration < 3*time.Second || track.Duration > 3200*time.Millisecond {
		t.Fatal(track.Duration)
	}
}
