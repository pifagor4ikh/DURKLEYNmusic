package youtube

import (
	"net/http/cookiejar"
	"testing"
	"testing/synctest"
	"time"
)

func TestIdleRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := New()
		first := c.yt
		check := func(wait time.Duration, released bool) {
			t.Helper()
			time.Sleep(wait)
			synctest.Wait()
			c.mu.Lock()
			defer c.mu.Unlock()
			if (c.yt != first) != released {
				t.Fatal("сброс клиента:", c.yt != first)
			}
		}
		c.use()()
		check(idleTimeout-time.Second, false)
		c.use()() // новый запрос продлевает срок
		check(idleTimeout-time.Second, false)
		check(time.Second, true)
		if c.yt.HTTPClient != c.http {
			t.Fatal("потерян HTTP-клиент")
		}
		// После сброса таймер работает снова.
		first = c.yt
		c.use()()
		check(idleTimeout, true)
	})
}

func TestLateTimerKeepsFreshClient(t *testing.T) {
	c := New()
	first := c.yt
	c.use()()
	c.release() // таймер сработал, пока шёл новый запрос
	if c.yt != first {
		t.Fatal("клиент сброшен сразу после запроса")
	}
}

func TestCookieClientHasNoTimer(t *testing.T) {
	c := New()
	c.http.Jar, _ = cookiejar.New(nil)
	c.use()()
	if c.idle != nil {
		t.Fatal("таймер удерживает временный клиент")
	}
}
