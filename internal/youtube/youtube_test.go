package youtube

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	yt "github.com/kkdai/youtube/v2"
)

func TestVideoID(t *testing.T) {
	const id = "xtxjm7ciwmc"
	for _, link := range []string{
		"https://www.youtube.com/watch?v=" + id,
		"https://music.youtube.com/watch?v=" + id + "&list=abc",
		"https://youtu.be/" + id + "?t=10",
		"https://www.youtube.com/shorts/" + id,
		" http://m.youtube.com/watch?v=" + id + " ",
	} {
		if got, err := videoID(link); err != nil || got != id {
			t.Errorf("%q: %q, %v", link, got, err)
		}
	}
	for _, link := range []string{
		"", "группа крови", id,
		"https://example.com/watch?v=" + id,
		"https://youtube.com.example.com/watch?v=" + id,
		"https://www.youtube.com/playlist?list=abc",
		"https://youtu.be/../../../ab",
		"file:///watch?v=" + id,
	} {
		if got, err := videoID(link); err == nil {
			t.Errorf("%q: ждали ошибку, получили %q", link, got)
		}
	}
}

func TestPick(t *testing.T) {
	all := yt.FormatList{{ItagNo: 251, ContentLength: 1}, {ItagNo: 140, ContentLength: 1}, {ItagNo: 250, ContentLength: 1}, {ItagNo: 249, ContentLength: 1}}
	tests := []struct {
		name    string
		formats yt.FormatList
		bitrate int
		want    int
	}{
		{"обычный канал", all, 64_000, 250},
		{"канал получше", all, 96_000, 251},
		{"нет 250", yt.FormatList{all[0], all[3]}, 64_000, 249},
		{"только 251", all[:1], 64_000, 251},
		{"нет Opus", all[1:2], 64_000, 0},
	}
	for _, tt := range tests {
		got := 0
		if f := pick(tt.formats, tt.bitrate); f != nil {
			got = f.ItagNo
		}
		if got != tt.want {
			t.Errorf("%s: %d, ждали %d", tt.name, got, tt.want)
		}
	}
}

func TestRangeReader(t *testing.T) {
	data := bytes.Repeat([]byte("музыка"), 60_000)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 { // один сбой посередине
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()

	r := &rangeReader{ctx: t.Context(), http: srv.Client(), url: srv.URL, size: int64(len(data))}
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("прочитано %d из %d, %v", len(got), len(data), err)
	}
}

func TestRangeReaderRefreshesLink(t *testing.T) {
	data := bytes.Repeat([]byte("музыка"), 60_000)
	var old atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
		if old.Add(1) > 1 { // первый кусок отдаём, дальше отказ
			w.WriteHeader(http.StatusForbidden)
			return
		}
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	})
	mux.HandleFunc("/new", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	r := &rangeReader{ctx: t.Context(), http: srv.Client(), url: srv.URL + "/old", size: int64(len(data))}
	r.refresh = func(context.Context) (string, error) { return srv.URL + "/new", nil }
	got, err := io.ReadAll(r)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("прочитано %d из %d, %v", len(got), len(data), err)
	}
	if r.refreshes != 1 {
		t.Fatalf("новых ссылок: %d, ждали 1", r.refreshes)
	}
}

func TestRangeReaderGivesUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	r := &rangeReader{ctx: t.Context(), http: srv.Client(), url: srv.URL, size: 10}
	r.refresh = func(context.Context) (string, error) { return srv.URL, nil }
	if _, err := io.ReadAll(r); err != statusError(http.StatusForbidden) {
		t.Fatalf("получили %v", err)
	}
	if r.refreshes > attempts {
		t.Fatalf("слишком много попыток: %d", r.refreshes)
	}
}

func TestRangeReaderDoesNotRetryRefusal(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	r := &rangeReader{ctx: t.Context(), http: srv.Client(), url: srv.URL, size: 10}
	if _, err := io.ReadAll(r); err == nil {
		t.Fatal("ждали ошибку")
	}
	if calls.Load() != 1 {
		t.Fatalf("запросов: %d, ждали 1", calls.Load())
	}
}
