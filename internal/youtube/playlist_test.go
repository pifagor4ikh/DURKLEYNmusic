package youtube

import (
	"strings"
	"testing"
)

func TestPlaylistID(t *testing.T) {
	const id = "OLAK5uy_0123456789-abcdefghijklmnopqrstuvwxyz"
	for _, link := range []string{
		"https://music.youtube.com/playlist?list=" + id + "&si=abc",
		"https://www.youtube.com/watch?v=abcdefghijk&list=" + id + "&index=2",
		"https://youtu.be/abcdefghijk?list=" + id,
		"https://m.youtube.com/playlist?si=" + strings.Repeat("a", 250) + "&list=" + id,
	} {
		if got, ok := PlaylistID(link); !ok || got != id {
			t.Fatal(link, got)
		}
	}
	for _, link := range []string{
		"https://youtube.com.example.org/playlist?list=" + id,
		"https://example.org@youtube.com/playlist?list=" + id,
		"https://youtube.com/playlist?list=../" + id,
		"https://youtu.be/abcdefghijk", "альбом", "https://www.youtube.com/playlist?list=",
	} {
		if _, ok := PlaylistID(link); ok {
			t.Fatal(link)
		}
	}
}
