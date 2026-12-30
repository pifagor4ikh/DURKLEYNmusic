package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
)

type Album struct{ ID, Title, Details string }

// Оставляем место для префикса album: в 64 байтах кнопки Telegram.
var albumID = regexp.MustCompile("^OLAK5uy_[A-Za-z0-9_-]{5,50}$")

func ValidAlbumID(id string) bool { return albumID.MatchString(id) }

func (c *Client) Albums(ctx context.Context, query string) ([]Album, error) {
	body, err := json.Marshal(map[string]any{
		"context": map[string]any{"client": map[string]string{"clientName": "WEB_REMIX", "clientVersion": "1.20250219.01.00", "hl": "ru"}},
		"query":   query,
		"params":  "EgWKAQIYAWoKEAkQBRAKEAMQBA%3D%3D", // Фильтр «Альбомы».
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://music.youtube.com/youtubei/v1/search?prettyPrint=false", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://music.youtube.com")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 {
		return nil, ErrLimited
	}
	if resp.StatusCode != 200 {
		return nil, statusError(resp.StatusCode)
	}
	return parseAlbums(resp.Body)
}

type albumItem struct {
	FlexColumns []struct {
		MusicResponsiveListItemFlexColumnRenderer struct {
			Text struct{ Runs []struct{ Text string } }
		}
	}
	Overlay struct {
		MusicItemThumbnailOverlayRenderer struct {
			Content struct {
				MusicPlayButtonRenderer struct {
					PlayNavigationEndpoint struct{ WatchPlaylistEndpoint struct{ PlaylistID string } }
				}
			}
		}
	}
}

func (item *albumItem) column(i int) string {
	if len(item.FlexColumns) <= i {
		return ""
	}
	var s strings.Builder
	for _, run := range item.FlexColumns[i].MusicResponsiveListItemFlexColumnRenderer.Text.Runs {
		s.WriteString(run.Text)
	}
	return strings.TrimSpace(s.String())
}

func parseAlbums(r io.Reader) ([]Album, error) {
	var response struct {
		Contents struct {
			TabbedSearchResultsRenderer struct {
				Tabs []struct {
					TabRenderer struct {
						Content struct {
							SectionListRenderer struct {
								Contents []struct {
									MusicShelfRenderer struct {
										Contents []struct{ MusicResponsiveListItemRenderer albumItem }
									}
								}
							}
						}
					}
				}
			}
		}
	}
	if err := json.NewDecoder(io.LimitReader(r, 4<<20)).Decode(&response); err != nil {
		return nil, err
	}
	tabs := response.Contents.TabbedSearchResultsRenderer.Tabs
	if len(tabs) == 0 {
		return nil, errors.New("неизвестный формат выдачи YouTube Music")
	}
	var albums []Album
	seen := map[string]bool{}
	for _, section := range tabs[0].TabRenderer.Content.SectionListRenderer.Contents {
		for _, entry := range section.MusicShelfRenderer.Contents {
			item := entry.MusicResponsiveListItemRenderer
			id := item.Overlay.MusicItemThumbnailOverlayRenderer.Content.MusicPlayButtonRenderer.PlayNavigationEndpoint.WatchPlaylistEndpoint.PlaylistID
			title := item.column(0)
			if !ValidAlbumID(id) || seen[id] || title == "" {
				continue
			}
			seen[id] = true
			albums = append(albums, Album{id, title, strings.TrimPrefix(item.column(1), "Альбом • ")})
			if len(albums) == 5 {
				return albums, nil
			}
		}
	}
	return albums, nil
}
