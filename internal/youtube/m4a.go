package youtube

import (
	"context"
	"errors"
	"net/http"
	"strings"

	yt "github.com/kkdai/youtube/v2"
)

type M4A struct {
	*Track
	Author string
	Size   int64
}

// M4A использует ту же сессию и чтение по частям, что и голосовой бот.
func (c *Client) M4A(ctx context.Context, id string) (*M4A, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, err := c.yt.GetVideoContext(ctx, id)
	if err != nil {
		return nil, wrap(err)
	}
	if v.IsLiveNow || v.Duration <= 0 {
		return nil, ErrLive
	}
	f := pickM4A(v.Formats)
	if f == nil {
		return nil, ErrNoAudio
	}
	link, err := c.yt.GetStreamURLContext(ctx, v, f)
	if err != nil {
		return nil, wrap(err)
	}
	return &M4A{
		Track:  &Track{Title: v.Title, Duration: v.Duration, id: id, format: f, url: link, client: c},
		Author: v.Author,
		Size:   f.ContentLength,
	}, nil
}

func pickM4A(formats yt.FormatList) *yt.Format {
	for _, tag := range []int{140, 139, 141} {
		var first *yt.Format
		for i := range formats {
			f := &formats[i]
			if f.ItagNo != tag || f.ContentLength <= 0 || !strings.HasPrefix(f.MimeType, "audio/mp4") {
				continue
			}
			if f.AudioTrack != nil && f.AudioTrack.AudioIsDefault {
				return f
			}
			if first == nil {
				first = f
			}
		}
		if first != nil {
			return first
		}
	}
	return nil
}

func IsLimited(err error) bool {
	return errors.Is(err, ErrLimited) || errors.Is(err, statusError(http.StatusTooManyRequests))
}
