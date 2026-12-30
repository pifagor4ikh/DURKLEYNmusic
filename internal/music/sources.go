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

var ErrNoTitle = errors.New("неизвестно название трека")

func (s *Sources) fetch(ctx context.Context, q string, link bool, bitrate int, out *boundedFile) (metadata, error) {
	var m metadata
	title := q
	if link {
		title = ""
	}
	sc := func() error {
		if title == "" {
			return ErrNoTitle
		}
		var err error
		m, err = external(ctx, "scsearch5:"+title, true, bitrate, out)
		return err
	}
	err := s.Do(ctx, func(client *youtube.Client) error {
		target := q
		var err error
		if !link {
			result, searchErr := client.Search(ctx, q)
			target, err = result.Link, searchErr
		}
		if err == nil {
			var t *youtube.Track
			t, err = client.Track(ctx, target, bitrate)
			if err == nil {
				if link {
					title = t.Title
				}
				if err = out.reset(); err != nil {
					return err
				}
				if _, err = io.Copy(out, t.Open(ctx)); err == nil {
					m, err = out.check(ctx, t.Title, t.Duration)
				}
			}
		}
		if err == nil || youtube.IsLimited(err) || errors.Is(err, youtube.ErrLive) || errors.Is(err, errSize) || ctx.Err() != nil {
			return err
		}
		if !client.Authenticated() {
			if target == "" {
				target = "ytsearch1:" + q
			}
			var fallbackErr error
			m, fallbackErr = external(ctx, target, false, bitrate, out)
			if fallbackErr == nil {
				return nil
			}
			if link && m.Title != "" {
				title = m.Title
			}
			err = errors.Join(err, fallbackErr)
			if youtube.IsLimited(err) || ctx.Err() != nil {
				return err
			}
		}
		if scErr := sc(); scErr != nil {
			return errors.Join(err, scErr)
		}
		return nil
	}, sc)
	return m, err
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
