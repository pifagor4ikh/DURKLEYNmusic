package youtube

import (
	"time"

	yt "github.com/kkdai/youtube/v2"
)

// Столько же kkdai/youtube считает скрипт плеера свежим, поэтому сброс
// не добавляет загрузок.
const idleTimeout = 5 * time.Minute

// use занимает клиент на время запроса. Возвращённая функция освобождает его.
func (c *Client) use() func() {
	c.mu.Lock()
	return func() {
		defer c.mu.Unlock()
		if c.Authenticated() {
			return // клиент с куками живёт один запрос
		}
		c.used = time.Now()
		if c.idle == nil {
			c.idle = time.AfterFunc(idleTimeout, c.release)
		} else {
			c.idle.Reset(idleTimeout)
		}
	}
}

// release освобождает скрипт плеера: сама библиотека хранит его и после устаревания.
func (c *Client) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Пока таймер ждал блокировку, мог пройти новый запрос.
	if time.Since(c.used) >= idleTimeout {
		c.yt = &yt.Client{HTTPClient: c.http}
	}
}
