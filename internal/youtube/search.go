package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	yt "github.com/kkdai/youtube/v2"
)

var ErrNotFound = errors.New("трек не найден")

// Query возвращает каноническую ссылку или текст для поиска.
func Query(raw string) (string, bool, error) {
	q := strings.TrimSpace(raw)
	if q == "" {
		return "", false, ErrNotFound
	}
	if strings.Contains(q, "://") || strings.HasPrefix(q, "//") {
		id, err := videoID(q)
		if err != nil {
			return "", false, err
		}
		return "https://youtu.be/" + id, true, nil
	}
	return q, false, nil
}

type Result struct{ Link, Title string }

// Search берёт первое обычное видео с указанной длительностью.
func (c *Client) Search(ctx context.Context, q string) (Result, error) {
	web := yt.WebClient
	body, err := json.Marshal(map[string]any{
		"context": map[string]any{"client": map[string]string{"clientName": web.Name, "clientVersion": web.Version, "hl": "ru"}},
		"query":   q, "params": "EgIQAQ%3D%3D",
	})
	if err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://www.youtube.com/youtubei/v1/search?prettyPrint=false", bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", web.UserAgent)
	resp, err := c.http.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 429 {
		return Result{}, ErrLimited
	}
	if resp.StatusCode != 200 {
		return Result{}, statusError(resp.StatusCode)
	}
	return parseSearch(resp.Body)
}

type videoResult struct {
	ID       string    `json:"videoId"`
	Length   *struct{} `json:"lengthText"`
	Upcoming *struct{} `json:"upcomingEventData"`
	Title    struct{ Runs []struct{ Text string } }
}

func parseSearch(r io.Reader) (Result, error) {
	var response struct {
		Contents struct {
			TwoColumnSearchResultsRenderer struct {
				PrimaryContents struct {
					SectionListRenderer struct {
						Contents []struct {
							ItemSectionRenderer struct {
								Contents []struct{ VideoRenderer videoResult }
							}
						}
					}
				}
			}
		}
	}
	if err := json.NewDecoder(io.LimitReader(r, 4<<20)).Decode(&response); err != nil {
		return Result{}, err
	}
	for _, section := range response.Contents.TwoColumnSearchResultsRenderer.PrimaryContents.SectionListRenderer.Contents {
		for _, item := range section.ItemSectionRenderer.Contents {
			v := item.VideoRenderer
			if v.Length == nil || v.Upcoming != nil {
				continue
			}
			link := "https://youtu.be/" + v.ID
			if id, err := videoID(link); err != nil || id != v.ID {
				continue
			}
			var title strings.Builder
			for _, run := range v.Title.Runs {
				title.WriteString(run.Text)
			}
			return Result{link, title.String()}, nil
		}
	}
	return Result{}, ErrNotFound
}
