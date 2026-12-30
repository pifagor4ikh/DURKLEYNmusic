// Package youtube находит звук видео на YouTube и читает его по частям.
package youtube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	yt "github.com/kkdai/youtube/v2"
)

var (
	ErrBadURL  = errors.New("это не ссылка на видео YouTube")
	ErrLive    = errors.New("прямые эфиры не поддерживаются")
	ErrNoAudio = errors.New("у видео нет подходящего звука")
	ErrLimited = errors.New("YouTube временно ограничил запросы")
)

// Качества Opus на YouTube: 251 — около 130 кбит/с, 250 — около 70, 249 — около 50.
var (
	itagsNormal = []int{250, 249, 251}
	itagsHigh   = []int{251, 250, 249}
)

// Track — трек, готовый к проигрыванию.
type Track struct {
	Title    string
	Duration time.Duration

	id     string
	format *yt.Format
	url    string
	client *Client
	video  *yt.Video
}

type Client struct {
	mu   sync.Mutex // запросы к YouTube идут по одному
	yt   *yt.Client
	http *http.Client
	used time.Time   // конец последнего запроса
	idle *time.Timer // сброс yt в простое
}

func New() *Client {
	h := &http.Client{Timeout: 30 * time.Second}
	return &Client{yt: &yt.Client{HTTPClient: h}, http: h}
}

// Track возвращает метаданные даже при ошибке выбора Opus, чтобы можно было вызвать UseM4A.
func (c *Client) Track(ctx context.Context, link string, bitrate int) (*Track, error) {
	id, err := videoID(link)
	if err != nil {
		return nil, err
	}

	defer c.use()()

	video, err := c.yt.GetVideoContext(ctx, id)
	if err != nil {
		return nil, wrap(err)
	}
	if video.Duration <= 0 {
		return nil, ErrLive
	}
	t := &Track{Title: video.Title, Duration: video.Duration, id: id, client: c, video: video}
	return t, t.selectFormat(ctx, pick(video.Formats, bitrate))
}

// UseM4A выбирает запасную дорожку из уже полученного списка форматов.
func (t *Track) UseM4A(ctx context.Context) error {
	defer t.client.use()()
	if t.video == nil {
		return ErrNoAudio
	}
	return t.selectFormat(ctx, pickM4A(t.video.Formats))
}

func (t *Track) selectFormat(ctx context.Context, format *yt.Format) error {
	if format == nil {
		return ErrNoAudio
	}
	link, err := t.client.yt.GetStreamURLContext(ctx, t.video, format)
	if err != nil {
		return wrap(err)
	}
	t.format, t.url = format, link
	return nil
}

// refresh получает новую ссылку на тот же файл. YouTube иногда посреди трека
// перестаёт отдавать звук по старой, помогает только новая сессия.
func (t *Track) refresh(ctx context.Context) (string, error) {
	c := t.client
	defer c.use()()

	c.yt = &yt.Client{HTTPClient: c.http}
	video, err := c.yt.GetVideoContext(ctx, t.id)
	if err != nil {
		return "", wrap(err)
	}
	for i := range video.Formats {
		f := &video.Formats[i]
		if f.ItagNo == t.format.ItagNo && f.ContentLength == t.format.ContentLength && f.LastModified == t.format.LastModified {
			streamURL, err := c.yt.GetStreamURLContext(ctx, video, f)
			return streamURL, wrap(err)
		}
	}
	return "", ErrNoAudio
}

// Open начинает чтение звука выбранной дорожки.
func (t *Track) Open(ctx context.Context) io.Reader {
	return &rangeReader{
		ctx:     ctx,
		http:    t.client.http,
		url:     t.url,
		size:    t.format.ContentLength,
		refresh: t.refresh,
	}
}

func pick(formats yt.FormatList, bitrate int) *yt.Format {
	itags := itagsNormal
	if bitrate > 64_000 {
		itags = itagsHigh
	}
	for _, itag := range itags {
		var found *yt.Format
		for i := range formats {
			f := &formats[i]
			if f.ItagNo != itag || f.ContentLength == 0 {
				continue
			}
			// У видео с дубляжом несколько дорожек, нужна основная.
			if f.AudioTrack != nil && f.AudioTrack.AudioIsDefault {
				return f
			}
			if found == nil {
				found = f
			}
		}
		if found != nil {
			return found
		}
	}
	return nil
}

func videoID(link string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", ErrBadURL
	}
	host := strings.ToLower(u.Hostname())
	var id string
	switch host {
	case "youtu.be":
		id = strings.Trim(u.Path, "/")
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		id = u.Query().Get("v")
		for _, prefix := range []string{"/shorts/", "/live/", "/embed/"} {
			if rest, ok := strings.CutPrefix(u.Path, prefix); ok {
				id = strings.Trim(rest, "/")
			}
		}
	}
	if len(id) != 11 || strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_") != "" {
		return "", ErrBadURL
	}
	return id, nil
}

func wrap(err error) error {
	if errors.Is(err, yt.ErrRateLimited) || errors.Is(err, yt.ErrBotCheck) {
		return fmt.Errorf("%w: %w", ErrLimited, err)
	}
	return err
}
