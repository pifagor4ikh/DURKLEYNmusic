package youtube

import (
	"io"
	"net/http"
	"strings"
	"testing"

	yt "github.com/kkdai/youtube/v2"
)

func TestPickM4A(t *testing.T) {
	formats := yt.FormatList{
		{ItagNo: 251, MimeType: "audio/webm", ContentLength: 30},
		{ItagNo: 140, MimeType: "audio/mp4"},
		{ItagNo: 139, MimeType: "audio/mp4", ContentLength: 10},
		{ItagNo: 140, MimeType: "audio/mp4; codecs=\"mp4a.40.2\"", ContentLength: 20},
	}
	if pickM4A(formats) != &formats[3] || pickM4A(formats[:3]) != &formats[2] || pickM4A(formats[:2]) != nil {
		t.Fatal("неверный выбор M4A")
	}
}

type playerFixture struct{}

func (playerFixture) RoundTrip(req *http.Request) (*http.Response, error) {
	body := "/* локальная заглушка */"
	if strings.HasPrefix(req.URL.Path, "/embed/") {
		body = "/s/player/test/en_US/base.js"
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: req}, nil
}

func TestUseM4A(t *testing.T) {
	const link = "https://example.org/audio"
	client := New()
	client.http.Transport = playerFixture{}
	track := &Track{client: client, video: &yt.Video{Formats: yt.FormatList{
		{ItagNo: 140, MimeType: "audio/mp4", ContentLength: 30, URL: link},
	}}}
	if err := track.UseM4A(t.Context()); err != nil || track.url != link || track.format.ItagNo != 140 {
		t.Fatal("не удалось выбрать запасную дорожку", err)
	}
}
