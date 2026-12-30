package youtube

import (
	"strings"
	"testing"
)

func TestParseAlbums(t *testing.T) {
	const item = `{"musicResponsiveListItemRenderer":{
 "flexColumns":[
 {"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Пластинка"}]}}},
 {"musicResponsiveListItemFlexColumnRenderer":{"text":{"runs":[{"text":"Альбом • "},{"text":"Группа"},{"text":" • 2020"}]}}}],
 "overlay":{"musicItemThumbnailOverlayRenderer":{"content":{"musicPlayButtonRenderer":{"playNavigationEndpoint":{"watchPlaylistEndpoint":{"playlistId":"OLAK5uy_0123456789"}}}}}}}}`
	entries := strings.Join([]string{strings.Replace(item, "OLAK5uy_", "RD", 1), item, item, `{"videoRenderer":{"videoId":"abcdefghijk"}}`}, ",")
	data := `{"contents":{"tabbedSearchResultsRenderer":{"tabs":[{"tabRenderer":{"content":{"sectionListRenderer":{"contents":[{"musicShelfRenderer":{"contents":[` + entries + `]}}]}}}}]}}}`
	got, err := parseAlbums(strings.NewReader(data))
	if err != nil || len(got) != 1 || got[0] != (Album{"OLAK5uy_0123456789", "Пластинка", "Группа • 2020"}) {
		t.Fatal(got, err)
	}
	if _, err := parseAlbums(strings.NewReader("{}")); err == nil {
		t.Fatal("не распознан неверный ответ")
	}
}
