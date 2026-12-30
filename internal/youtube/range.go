package youtube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"time"
)

const (
	chunkSize    = 256 << 10 // около 30 секунд звука
	attempts     = 3
	maxRefreshes = 5 // на весь трек
)

type statusError int

func (e statusError) Error() string {
	return fmt.Sprintf("загрузка звука: %d %s", int(e), http.StatusText(int(e)))
}

// rangeReader качает файл кусками по мере чтения, поэтому в памяти лежит только один кусок.
type rangeReader struct {
	ctx  context.Context
	http *http.Client
	url  string
	size int64

	// refresh выдаёт новую ссылку взамен той, по которой пришёл отказ 403.
	refresh   func(context.Context) (string, error)
	refreshes int

	pos int64
	buf []byte
}

func (r *rangeReader) Read(p []byte) (int, error) {
	if len(r.buf) == 0 {
		if r.pos >= r.size {
			return 0, io.EOF
		}
		if err := r.fetch(); err != nil {
			return 0, err
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (r *rangeReader) fetch() error {
	var err error
	for i := range attempts {
		if i > 0 {
			select {
			case <-r.ctx.Done():
				return r.ctx.Err()
			case <-time.After(time.Duration(i) * time.Second):
			}
		}
		var retry bool
		if retry, err = r.fetchOnce(); err == nil {
			return nil
		}
		if r.http.Jar != nil {
			return err
		}
		if err == statusError(http.StatusForbidden) && r.refreshes < maxRefreshes {
			r.refreshes++
			slog.Warn("YouTube перестал отдавать звук, беру новую ссылку", "позиция", r.pos, "размер", r.size)
			link, refreshErr := r.refresh(r.ctx)
			if refreshErr != nil {
				return fmt.Errorf("%w, новая ссылка: %w", err, refreshErr)
			}
			r.url = link
			continue
		}
		if !retry {
			return err
		}
	}
	return err
}

func (r *rangeReader) fetchOnce() (retry bool, err error) {
	end := min(r.pos+chunkSize, r.size) - 1
	req, err := http.NewRequestWithContext(r.ctx, http.MethodGet, r.url, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", r.pos, end))

	resp, err := r.http.Do(req)
	if err != nil {
		// В ссылке есть подпись и наш IP, в журнал их не пишем.
		if urlErr := (*url.Error)(nil); errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return true, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return false, ErrLimited
	}
	if resp.StatusCode != http.StatusPartialContent {
		// При отказе и лимите не повторяем: повторы могут продлить блокировку.
		return resp.StatusCode >= 500, statusError(resp.StatusCode)
	}

	buf := make([]byte, end-r.pos+1)
	if _, err := io.ReadFull(resp.Body, buf); err != nil {
		return true, err
	}
	r.buf = buf
	r.pos = end + 1
	return false, nil
}
