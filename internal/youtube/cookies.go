package youtube

import (
	"bufio"
	"errors"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
)

var errCookies = errors.New("проверьте формат и права доступа к файлу YOUTUBE_COOKIES")

// WithCookies создаёт отдельную сессию на один запрос пользователя.
// Из файла Netscape берём только куки для https://www.youtube.com.
func WithCookies(path string) (*Client, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
		return nil, errCookies
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errCookies
	}
	defer f.Close()
	jar, _ := cookiejar.New(nil)
	origin := &url.URL{Scheme: "https", Host: "www.youtube.com", Path: "/"}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimPrefix(scanner.Text(), "#HttpOnly_")
		if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 7 {
			continue
		}
		host := strings.TrimPrefix(strings.ToLower(fields[0]), ".")
		if host != "www.youtube.com" && !(host == "youtube.com" && fields[1] == "TRUE") {
			continue
		}
		expires, err := strconv.ParseInt(fields[4], 10, 64)
		if err != nil && fields[4] != "" {
			continue
		}
		c := &http.Cookie{Name: fields[5], Value: fields[6], Path: fields[2], Secure: true}
		if expires != 0 {
			c.Expires = time.Unix(expires, 0)
		}
		if c.Valid() == nil {
			jar.SetCookies(origin, []*http.Cookie{c})
		}
	}
	if scanner.Err() != nil || len(jar.Cookies(origin)) == 0 {
		return nil, errCookies
	}
	client := New()
	client.http.Jar = jar
	return client, nil
}

func (c *Client) Authenticated() bool { return c.http.Jar != nil }

func (c *Client) Do(req *http.Request) (*http.Response, error) { return c.http.Do(req) }
