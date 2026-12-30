package youtube

import (
	"strings"
	"testing"

	yt "github.com/kkdai/youtube/v2"
)

func TestDefaultClient(t *testing.T) {
	if yt.DefaultClient.Name == yt.TVClient.Name {
		t.Fatal("TVClient требует слишком много памяти")
	}
}

func TestSearch(t *testing.T) {
	const data = `{"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[{"itemSectionRenderer":{"contents":[
 {"videoRenderer":{"videoId":"abcdefghijk"}},
 {"videoRenderer":{"videoId":"invalid","lengthText":{}}},
 {"videoRenderer":{"videoId":"12345678901","lengthText":{},"title":{"runs":[{"text":"Раз"},{"text":" два"}]}}}
 ]}}]}}}}}`
	v, err := parseSearch(strings.NewReader(data))
	if err != nil || v.Link != "https://youtu.be/12345678901" || v.Title != "Раз два" {
		t.Fatal(v, err)
	}
}

func TestQuery(t *testing.T) {
	q, link, err := Query("  Новая песня ")
	if err != nil || link || q != "Новая песня" {
		t.Fatal(q, link, err)
	}
	if _, _, err := Query("https://example.org"); err != ErrBadURL {
		t.Fatal(err)
	}
}
