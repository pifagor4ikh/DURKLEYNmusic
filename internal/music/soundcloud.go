package music

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type Candidate struct {
	Title, Artist, URL string
	Duration           float64
	playlist           string
}

type sound struct {
	Authorization string `json:"track_authorization"`
	Media         struct {
		Transcodings []struct {
			URL      string
			Duration int64
			Snipped  bool
			Format   struct {
				Protocol string
				Mime     string `json:"mime_type"`
			}
		}
	}

	Title, Policy string
	Duration      int64
	FullDuration  int64 `json:"full_duration"`
	Downloadable  bool
	Left          bool `json:"has_downloads_left"`
	User          struct{ Username string }
	Publisher     struct{ Artist string } `json:"publisher_metadata"`
}

var (
	soundLinks    = regexp.MustCompile(`<h2>\s*<a href="(/[a-zA-Z0-9_-]+/[a-zA-Z0-9_-]+)"`)
	errSoundLimit = errors.New("SoundCloud ограничил запросы")
	soundHTTP     = &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !soundHost(req.URL) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
)

func soundHost(u *url.URL) bool {
	h := u.Hostname()
	return u.Scheme == "https" && u.User == nil && u.Port() == "" && (h == "soundcloud.com" || h == "playback.media-streaming.soundcloud.cloud" || h == "api-v2.soundcloud.com" || strings.HasSuffix(h, ".sndcdn.com"))
}

func soundGet(ctx context.Context, link string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil || !soundHost(req.URL) {
		return nil, youtube.ErrNotFound
	}
	resp, err := soundHTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("SoundCloud недоступен")
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, errSoundLimit
	}
	return nil, youtube.ErrNotFound
}

func soundPage(ctx context.Context, link string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	r, err := soundGet(ctx, link)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 2<<20))
}

func parseSound(page []byte) (sound, string, error) {
	var track sound
	var client struct{ ID string }
	_, data, ok := bytes.Cut(page, []byte("window.__sc_hydration = "))
	if !ok {
		return track, "", youtube.ErrNotFound
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		return track, "", err
	}
	for dec.More() {
		var item struct {
			Hydratable string
			Data       json.RawMessage
		}
		if err := dec.Decode(&item); err != nil {
			return track, "", err
		}
		switch item.Hydratable {
		case "apiClient":
			if err := json.Unmarshal(item.Data, &client); err != nil {
				return track, "", err
			}
		case "sound":
			if err := json.Unmarshal(item.Data, &track); err != nil {
				return track, "", err
			}
		}
	}
	if track.Title == "" || client.ID == "" {
		return track, "", youtube.ErrNotFound
	}
	return track, client.ID, nil
}

func soundName(s string) string {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
	var name []string
	for _, w := range words {
		switch w {
		case "preview", "превью", "snippet", "official", "audio", "video", "full", "version":
		default:
			name = append(name, w)
		}
	}
	return strings.Join(name, " ")
}

func (s sound) identity() string {
	artist := s.Publisher.Artist
	if artist == "" {
		artist = s.User.Username
	}
	for _, sep := range []string{" - ", " – ", " — "} {
		if strings.Contains(s.Title, sep) {
			return soundName(s.Title)
		}
	}
	return soundName(artist + " " + s.Title)
}

func (s sound) resolve(ctx context.Context, client string) (string, error) {
	if !s.Downloadable || !s.Left || s.Duration <= 0 || s.Duration+2000 < s.FullDuration || (s.Policy != "ALLOW" && s.Policy != "MONETIZE") {
		return "", youtube.ErrNotFound
	}
	// Используем только полную звуковую дорожку из открытого плеера.
	for _, t := range s.Media.Transcodings {
		if t.Snipped || t.Duration+2000 < s.Duration || t.Format.Protocol != "hls" || !strings.HasPrefix(t.Format.Mime, "audio/mp4") {
			continue
		}
		u, err := url.Parse(t.URL)
		if err != nil || u.Host != "api-v2.soundcloud.com" || !strings.HasPrefix(u.Path, "/media/") {
			continue
		}
		q := u.Query()
		q.Set("client_id", client)
		q.Set("track_authorization", s.Authorization)
		u.RawQuery = q.Encode()
		data, err := soundPage(ctx, u.String())
		if err != nil {
			return "", err
		}
		var d struct{ URL string }
		if json.Unmarshal(data, &d) != nil {
			return "", youtube.ErrNotFound
		}
		playlist, err := url.Parse(d.URL)
		if err != nil || !soundHost(playlist) {
			return "", youtube.ErrNotFound
		}
		return d.URL, nil
	}
	return "", youtube.ErrNotFound
}

func SearchSoundCloud(ctx context.Context, q string) (Candidate, error) {
	page, err := soundPage(ctx, "https://soundcloud.com/search/sounds?q="+url.QueryEscape(q))
	if err != nil {
		return Candidate{}, err
	}
	var wanted string
	for _, match := range soundLinks.FindAllSubmatch(page, 5) {
		link := "https://soundcloud.com" + string(match[1])
		data, err := soundPage(ctx, link)
		if ctx.Err() != nil {
			return Candidate{}, ctx.Err()
		}
		if errors.Is(err, errSoundLimit) {
			return Candidate{}, err
		}
		if err != nil {
			continue
		}
		track, client, err := parseSound(data)
		if err != nil {
			continue
		}
		if wanted == "" {
			wanted = track.identity()
		}
		if wanted == "" || wanted != track.identity() {
			continue
		}
		playlist, err := track.resolve(ctx, client)
		if ctx.Err() != nil {
			return Candidate{}, ctx.Err()
		}
		if errors.Is(err, errSoundLimit) {
			return Candidate{}, err
		}
		if err != nil {
			continue
		}
		v := Candidate{Title: track.Title, Artist: track.Publisher.Artist, URL: link, Duration: float64(track.Duration) / 1000, playlist: playlist}
		// Плеер иногда помечает превью только в списке фрагментов.
		stream, err := v.segments(ctx, playlist)
		if errors.Is(err, youtube.ErrNotFound) {
			continue
		}
		if err != nil {
			return Candidate{}, err
		}
		stream.Close()
		return v, nil
	}
	return Candidate{}, youtube.ErrNotFound
}

func (v Candidate) open(ctx context.Context) (io.ReadCloser, error) {
	r, err := v.segments(ctx, v.playlist)
	if !errors.Is(err, youtube.ErrNotFound) {
		return r, err
	}
	// Срок действия ссылки мог истечь, пока пользователь выбирал трек.
	page, err := soundPage(ctx, v.URL)
	if err != nil {
		return nil, err
	}
	track, client, err := parseSound(page)
	if err != nil || track.Title != v.Title {
		return nil, youtube.ErrNotFound
	}
	link, err := track.resolve(ctx, client)
	if err != nil {
		return nil, err
	}
	return v.segments(ctx, link)
}

// Заголовок MP4 и фрагменты читаем по очереди. В памяти только список адресов.
func (v Candidate) segments(ctx context.Context, link string) (io.ReadCloser, error) {
	page, err := soundPage(ctx, link)
	if err != nil {
		return nil, err
	}
	scanner := bufio.NewScanner(bytes.NewReader(page))
	var urls []string
	var duration float64
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "#EXT-X-ENDLIST":
			if len(urls) < 2 || duration <= 0 || duration+2 < v.Duration {
				return nil, youtube.ErrNotFound
			}
			return &soundStream{ctx: ctx, urls: urls}, nil
		case strings.HasPrefix(line, "#EXTINF:"):
			value, _, _ := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			seconds, err := strconv.ParseFloat(value, 64)
			if err != nil || !(seconds > 0 && seconds <= 3600) {
				return nil, youtube.ErrNotFound
			}
			duration += seconds
			continue
		case strings.HasPrefix(line, "#EXT-X-MAP:URI=\""):
			line, _, _ = strings.Cut(strings.TrimPrefix(line, "#EXT-X-MAP:URI=\""), "\"")
		case strings.HasPrefix(line, "#EXT-X-KEY"), strings.HasPrefix(line, "#EXT-X-BYTERANGE"):
			return nil, youtube.ErrNotFound
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		}
		u, err := url.Parse(line)
		if err != nil || !soundHost(u) {
			return nil, youtube.ErrNotFound
		}
		urls = append(urls, line)
	}
	return nil, youtube.ErrNotFound
}

type soundStream struct {
	ctx     context.Context
	urls    []string
	current io.ReadCloser
}

func (s *soundStream) Read(p []byte) (int, error) {
	for {
		if s.current == nil {
			if len(s.urls) == 0 {
				return 0, io.EOF
			}
			r, err := soundGet(s.ctx, s.urls[0])
			if err != nil {
				return 0, err
			}
			s.current = r
			s.urls = s.urls[1:]
		}
		n, err := s.current.Read(p)
		if err != io.EOF {
			return n, err
		}
		s.current.Close()
		s.current = nil
		if n > 0 {
			return n, nil
		}
	}
}

func (s *soundStream) Close() error {
	if s.current != nil {
		return s.current.Close()
	}
	return nil
}
