package youtube

import (
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCookieScope(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.txt")
	data := "#HttpOnly_.youtube.com\tTRUE\t/\tTRUE\t0\ttest\tvalue\n.google.com\tTRUE\t/\tTRUE\t0\tother\tvalue\n.youtube.com\tTRUE\t/\tTRUE\t1\texpired\tvalue\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := WithCookies(path)
	if err != nil {
		t.Fatal(err)
	}
	for raw, want := range map[string]int{"https://www.youtube.com/results": 1, "http://www.youtube.com/": 0, "https://www.google.com/": 0, "https://soundcloud.com/": 0, "https://x.www.youtube.com/": 0} {
		u, _ := url.Parse(raw)
		if len(c.http.Jar.Cookies(u)) != want {
			t.Fatal(raw)
		}
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := WithCookies(path); err == nil {
			t.Fatal("доступ для других пользователей")
		}
	}
}
