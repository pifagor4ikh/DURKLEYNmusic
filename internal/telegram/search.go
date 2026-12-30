package telegram

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type result struct{ ID, Title, Duration string }

var videoID = regexp.MustCompile("^[a-zA-Z0-9_-]{11}$")

// Адаптер для Telegram до подключения общего поиска из пункта 2.
func search(ctx context.Context, client *youtube.Client, query string) ([]result, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://www.youtube.com/results?search_query="+url.QueryEscape(query), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, youtube.ErrLimited
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("поиск недоступен")
	}
	return parseResults(resp.Body)
}

type video struct {
	VideoID    string
	Title      struct{ Runs []struct{ Text string } }
	LengthText struct{ SimpleText string }
}

func parseResults(r io.Reader) ([]result, error) {
	// В разных вариантах страницы JSON находится в скрипте или отдельном элементе.
	// Пропускаем HTML до самого блока выдачи без сохранения страницы в памяти.
	reader := bufio.NewReader(io.LimitReader(r, 4<<20))
	const key = `"twoColumnSearchResultsRenderer":`
	for {
		_, err := reader.ReadSlice('{')
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return nil, errors.New("нет данных поиска")
		}
		prefix, _ := reader.Peek(len(key))
		if string(prefix) == key {
			break
		}
	}
	var response struct {
		TwoColumnSearchResultsRenderer struct {
			PrimaryContents struct {
				SectionListRenderer struct {
					Contents []struct {
						ItemSectionRenderer struct {
							Contents []struct{ VideoRenderer *video }
						}
					}
				}
			}
		}
	}
	if err := json.NewDecoder(io.MultiReader(strings.NewReader("{"), reader)).Decode(&response); err != nil {
		return nil, err
	}
	sections := response.TwoColumnSearchResultsRenderer.PrimaryContents.SectionListRenderer.Contents
	if sections == nil {
		return nil, errors.New("неизвестный формат выдачи")
	}
	var results []result
	seen := map[string]bool{}
	for _, s := range sections {
		for _, entry := range s.ItemSectionRenderer.Contents {
			v := entry.VideoRenderer
			if v == nil || !videoID.MatchString(v.VideoID) || seen[v.VideoID] || v.LengthText.SimpleText == "" {
				continue
			}
			var title strings.Builder
			for _, run := range v.Title.Runs {
				title.WriteString(run.Text)
			}
			if title.Len() == 0 {
				continue
			}
			seen[v.VideoID] = true
			results = append(results, result{v.VideoID, title.String(), v.LengthText.SimpleText})
			if len(results) == 5 {
				return results, nil
			}
		}
	}
	return results, nil
}
