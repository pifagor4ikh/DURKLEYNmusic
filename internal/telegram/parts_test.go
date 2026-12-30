package telegram

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	tg "github.com/go-telegram/bot"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

func TestLargeAudio(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("нет FFmpeg")
	}
	dir := t.TempDir()
	t.Chdir(dir)
	// Пустой блок перед фрагментами увеличивает файл без долгого кодирования.
	cmd := exec.CommandContext(t.Context(), "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "anullsrc", "-t", "3", "-movflags", "frag_keyframe+empty_moov+default_base_moof", "-f", "mp4", "pipe:1")
	data, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create("test.m4a")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := binary.BigEndian.Uint32(data)
	if _, err = f.Write(data[:n]); err != nil {
		t.Fatal(err)
	}
	if err = binary.Write(f, binary.BigEndian, uint32(maxAudioSize)); err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("free"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt(data[n:], maxAudioSize+int64(n)); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}

	calls := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 16); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		id := r.FormValue("audio")
		if id == "" {
			file, h, err := r.FormFile("audio")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			file.Close()
			if h.Size <= 0 || h.Size > maxAudioSize || r.FormValue("performer") != "Группа" {
				t.Error("неверная часть")
			}
			id = r.FormValue("title")
			calls <- id
		} else {
			calls <- "кэш " + id
		}
		if len(calls) == 2 || len(calls) == 5 {
			w.WriteHeader(429)
			fmt.Fprint(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":17}}`)
			return
		}
		fmt.Fprintf(w, `{"ok":true,"result":{"audio":{"file_id":%q}}}`, id)
	}))
	defer srv.Close()
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	b := &Bot{api: api, endpoint: srv.URL, dir: dir, sources: music.NewSources("")}
	b.source = func(context.Context, *youtube.Client, string) (audio, error) {
		return audio{"Запись", "Группа", 3, maxAudioSize + int64(len(data)), f}, nil
	}
	for range 2 {
		a := &album{job: job{chat: 1, list: "PL012345678910"}, ids: []string{"abcdefghijk"}}
		if delay := a.step(t.Context(), b); delay != 17*time.Second || a.sent != 0 || len(a.ids) != 1 {
			t.Fatal(delay, a)
		}
		a.step(t.Context(), b)
		if a.sent != 1 || len(a.ids) != 0 {
			t.Fatal(a)
		}
	}
	if len(calls) != 6 {
		t.Fatal(len(calls))
	}
	for _, want := range []string{"Запись · 1/2", "Запись · 2/2", "Запись · 2/2", "кэш Запись · 1/2", "кэш Запись · 2/2", "кэш Запись · 2/2"} {
		if got := <-calls; got != want {
			t.Fatalf("получено %q, нужно %q", got, want)
		}
	}
	if entries, err := os.ReadDir(".tmp"); err != nil || len(entries) != 0 {
		t.Fatal("остались временные файлы", err)
	}
}
