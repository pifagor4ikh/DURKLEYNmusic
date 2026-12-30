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
	sc := func(ctx context.Context) error {
		if title == "" {
			return ErrNoTitle
		}
		v, err := SearchSoundCloud(ctx, title)
		if err != nil {
			return err
		}
		src, err := v.open(ctx)
		if err != nil {
			return err
		}
		defer src.Close()
		m, err = out.convert(ctx, src, bitrate, v.Title, time.Duration(v.Duration*float64(time.Second)))
		return err
	}
	err := s.Do(ctx, loadTimeout, func(ctx context.Context, client *youtube.Client) error {
		target := q
		var err error
		if !link {
			result, searchErr := client.Search(ctx, q)
			target, err = result.Link, searchErr
		}
		if err == nil {
			t, trackErr := client.Track(ctx, target, bitrate)
			err = trackErr
			if t != nil {
				if link {
					title = t.Title
				}
				m, err = out.youtube(ctx, t, bitrate, trackErr, !client.Authenticated())
			}
		}
		if !canFallback(ctx, err) {
			return err
		}
		if scErr := sc(ctx); scErr != nil {
			return errors.Join(err, scErr)
		}
		return nil
	}, sc)
	return m, err
}

func (f *boundedFile) youtube(ctx context.Context, t *youtube.Track, bitrate int, err error, allowM4A bool) (metadata, error) {
	if err == nil {
		if err = f.reset(); err != nil {
			return metadata{}, err
		}
		if _, err = io.Copy(f, t.Open(ctx)); err == nil {
			var m metadata
			m, err = f.check(ctx, t.Title, t.Duration)
			if err == nil {
				return m, nil
			}
		}
	}
	if !allowM4A || !canFallback(ctx, err) {
		return metadata{}, err
	}
	if altErr := t.UseM4A(ctx); altErr != nil {
		return metadata{}, errors.Join(err, altErr)
	}
	return f.convert(ctx, t.Open(ctx), bitrate, t.Title, t.Duration)
}

func canFallback(ctx context.Context, err error) bool {
	return err != nil && !youtube.IsLimited(err) && !errors.Is(err, youtube.ErrLive) && !errors.Is(err, errSize) && ctx.Err() == nil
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
