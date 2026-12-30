package youtube

import (
	"context"
	"net/url"
	"strings"

	yt "github.com/kkdai/youtube/v2"
)

// PlaylistID распознаёт как страницу альбома, так и ссылку на трек в нём.
func PlaylistID(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", false
	}
	switch strings.ToLower(u.Hostname()) {
	case "youtube.com", "www.youtube.com", "music.youtube.com", "m.youtube.com", "youtu.be":
	default:
		return "", false
	}
	id := u.Query().Get("list")
	parsed, err := yt.ExtractPlaylistID(id)
	if err != nil || parsed != id {
		return "", false
	}
	return id, true
}

// Playlist сохраняет только порядок и идентификаторы. Звук читается по одному треку.
func (c *Client) Playlist(ctx context.Context, id string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p, err := c.yt.GetPlaylistContext(ctx, id)
	if err != nil {
		return nil, wrap(err)
	}
	ids := make([]string, 0, len(p.Videos))
	for _, v := range p.Videos {
		if v != nil {
			ids = append(ids, v.ID)
		}
	}
	return ids, nil
}
