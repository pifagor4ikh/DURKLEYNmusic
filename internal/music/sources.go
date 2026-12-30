package music

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/webm"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type sources struct{ yt *youtube.Client }

func (s *sources) fetch(ctx context.Context, q string, link bool, bitrate int, out *boundedFile) (metadata, error) {
	target, title := q, ""
	var err error
	if !link {
		var result youtube.Result
		result, err = s.yt.Search(ctx, q)
		target, title = result.Link, result.Title
	}
	if err == nil {
		var t *youtube.Track
		t, err = s.yt.Track(ctx, target, bitrate)
		if t != nil {
			title = t.Title
			if err = out.reset(); err != nil {
				return metadata{}, err
			}
			if _, err = io.Copy(out, t.Open(ctx)); err == nil {
				var checked metadata
				checked, err = out.check(ctx, title, t.Duration)
				if err == nil {
					return checked, nil
				}
			}
		}
	}
	if ctx.Err() != nil {
		return metadata{}, ctx.Err()
	}
	if errors.Is(err, youtube.ErrLive) || errors.Is(err, errSize) {
		return metadata{}, err
	}
	// При лимите не обращаемся к YouTube повторно.
	if !errors.Is(err, youtube.ErrLimited) {
		if target == "" {
			target = "ytsearch1:" + q
		}
		m, fallbackErr := external(ctx, target, false, bitrate, out)
		if fallbackErr == nil {
			return m, nil
		}
		if m.Title != "" {
			title = m.Title
		}
		err = errors.Join(err, fallbackErr)
	}
	if link && title == "" {
		return metadata{}, err
	}
	if link {
		q = title
	}
	if ctx.Err() != nil {
		return metadata{}, ctx.Err()
	}
	m, scErr := external(ctx, "scsearch5:"+q, true, bitrate, out)
	if scErr != nil {
		return metadata{}, errors.Join(err, scErr)
	}
	return m, nil
}

func (f *boundedFile) reset() error {
	if err := f.file.Truncate(0); err != nil {
		return err
	}
	_, err := f.file.Seek(headerSize, io.SeekStart)
	return err
}

// Проверяем формат и длительность до публикации, в том числе у отрывков без пометки.
func (f *boundedFile) check(ctx context.Context, title string, duration time.Duration) (metadata, error) {
	if _, err := f.file.Seek(headerSize, io.SeekStart); err != nil {
		return metadata{}, err
	}
	r := webm.NewReader(f.file)
	var length time.Duration
	for {
		if err := ctx.Err(); err != nil {
			return metadata{}, err
		}
		_, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return metadata{}, err
		}
		length += 20 * time.Millisecond
	}
	if length == 0 || length+2*time.Second < duration {
		return metadata{}, fmt.Errorf("получен только отрывок длиной %s", length)
	}
	return metadata{Title: title, Duration: length}, nil
}
