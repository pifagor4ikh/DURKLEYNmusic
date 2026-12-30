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
	// У «Моего микса» короткий ID RDMM, библиотека его не принимает.
	if IsMix(id) {
		return id, true
	}
	parsed, err := yt.ExtractPlaylistID(id)
	if err != nil || parsed != id {
		return "", false
	}
	return id, true
}

// IsMix распознаёт бесконечные миксы: YouTube не отдаёт их списком.
// Подборки YouTube Music RDCLAK… открываются как обычные плейлисты.
func IsMix(list string) bool {
	return strings.HasPrefix(list, "RD") && !strings.HasPrefix(list, "RDCLAK")
}

// VideoID возвращает видео, на которое указывает ссылка.
func VideoID(link string) (string, bool) {
	id, err := videoID(link)
	return id, err == nil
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
