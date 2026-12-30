package music

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type soundTransport func(*http.Request) (*http.Response, error)

func (f soundTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func mockSound(t *testing.T, handler func(*http.Request) (int, string)) {
	t.Helper()
	old := soundHTTP.Transport
	t.Cleanup(func() { soundHTTP.Transport = old })
	soundHTTP.Transport = soundTransport(func(r *http.Request) (*http.Response, error) {
		code, body := handler(r)
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
}

func TestSoundSearch(t *testing.T) {
	mockSound(t, func(r *http.Request) (int, string) {
		page := func(title string, download bool, duration int) string {
			return fmt.Sprintf(`window.__sc_hydration = [{"hydratable":"apiClient","data":{"id":"web"}},{"hydratable":"sound","data":{"title":"%s","id":123,"downloadable":%t,"has_downloads_left":true,"media":{"transcodings":[{"url":"https://api-v2.soundcloud.com/media/test","duration":90000,"format":{"protocol":"hls","mime_type":"audio/mp4"}}]},"policy":"ALLOW","duration":%d,"full_duration":90000}}];</script>`, title, download, duration)
		}
		switch r.URL.Path {
		case "/search/sounds":
			return 200, `<h2><a href="/a/1"><h2><a href="/a/2"><h2><a href="/a/3"><h2><a href="/a/4">`
		case "/a/1":
			return 200, page("Автор - Песня (Preview)", true, 30000)
		case "/a/2":
			return 200, page("Автор - Песня (Remix)", true, 90000)
		case "/a/3":
			return 200, page("Автор - Песня", false, 90000)
		case "/a/4":
			return 200, page("Автор — Песня", true, 90000)
		case "/test":
			return 200, "#EXTM3U\n#EXT-X-MAP:URI=\"https://cf.sndcdn.com/init\"\n#EXTINF:90,\nhttps://cf.sndcdn.com/audio\n#EXT-X-ENDLIST"
		case "/media/test":
			if r.URL.Query().Get("client_id") != "web" {
				t.Fatal(r.URL.Path)
			}
			return 200, `{"url":"https://cf.sndcdn.com/test"}`
		}
		t.Fatal(r.URL.Path)
		return 404, ""
	})
	v, err := SearchSoundCloud(t.Context(), "Автор Песня")
	if err != nil || v.URL != "https://soundcloud.com/a/4" || v.Duration != 90 {
		t.Fatal(v, err)
	}
}

func TestSoundLimit(t *testing.T) {
	mockSound(t, func(r *http.Request) (int, string) {
		if r.URL.Path == "/search/sounds" {
			return 200, `<h2><a href="/a/1"><h2><a href="/a/2">`
		}
		if r.URL.Path != "/a/1" {
			t.Fatal(r.URL.Path)
		}
		return 429, ""
	})
	if _, err := SearchSoundCloud(t.Context(), "трек"); !errors.Is(err, errSoundLimit) {
		t.Fatal(err)
	}
}

func TestLocalConversion(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	data, err := exec.CommandContext(ctx, "ffmpeg", "-f", "lavfi", "-i", "anullsrc", "-t", "3", "-c:a", "aac", "-movflags", "frag_keyframe+empty_moov", "-f", "mp4", "pipe:1").Output()
	if err != nil {
		t.Fatal(err)
	}
	mockSound(t, func(r *http.Request) (int, string) {
		if r.URL.Path == "/test.m3u8" {
			return 200, "#EXTM3U\n#EXT-X-MAP:URI=\"https://cf.sndcdn.com/init\"\n#EXTINF:3,\nhttps://cf.sndcdn.com/audio\n#EXT-X-ENDLIST"
		}
		if r.URL.Path == "/init" {
			return 200, string(data[:100])
		}
		return 200, string(data[100:])
	})
	f, err := os.CreateTemp(t.TempDir(), "mp3-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	v := Candidate{playlist: "https://cf.sndcdn.com/test.m3u8", Duration: 3}
	size, err := SoundCloudMP3(ctx, v, f, 1<<20)
	if err != nil || size < 1000 {
		t.Fatal(size, err)
	}
	if pos, err := f.Seek(0, 1); pos != 0 || err != nil {
		t.Fatal(pos, err)
	}
	l := library(t, 1<<20)
	l.fetch = func(ctx context.Context, _ string, _ bool, n int, f *boundedFile) (metadata, error) {
		return f.convert(ctx, bytes.NewReader(data), n, "тишина", 3*time.Second)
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

func TestRejectSoundPlaylist(t *testing.T) {
	for _, part := range []string{"https://cf.sndcdn.com/song", "https://cf.sndcdn.com.evil.example/song", "http://cf.sndcdn.com/song"} {
		t.Run(part, func(t *testing.T) {
			mockSound(t, func(r *http.Request) (int, string) {
				return 200, "#EXTM3U\n#EXT-X-MAP:URI=\"https://cf.sndcdn.com/init\"\n#EXTINF:30,\n" + part + "\n#EXT-X-ENDLIST"
			})
			v := Candidate{Duration: 30}
			if part == "https://cf.sndcdn.com/song" {
				v.Duration = 120
			}
			if _, err := v.segments(t.Context(), "https://cf.sndcdn.com/playlist"); err == nil {
				t.Fatal("принят отрывок или посторонний адрес")
			}
		})
	}
}
