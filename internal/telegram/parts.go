package telegram

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	maxAudioSize  = 50 << 20
	maxSourceSize = 512 << 20
)

func audioExtension(j job) string {
	if scID.MatchString(j.id) {
		return ".mp3"
	}
	return ".m4a"
}

func sendParts(ctx context.Context, endpoint string, j job, a audio) (string, error) {
	if a.size > maxSourceSize || a.duration <= 0 {
		return "", tooLarge
	}
	if err := os.MkdirAll(".tmp", 0700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(".tmp", "audio-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)

	// Оставляем запас на колебания битрейта и заголовки контейнера.
	count := (a.size + (40 << 20) - 1) / (40 << 20)
	seconds := max(1, (a.duration+int(count)-1)/int(count))
	input := &io.LimitedReader{R: a.data, N: a.size}
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-loglevel", "error", "-xerror",
		"-protocol_whitelist", "pipe", "-i", "pipe:0", "-map", "0:a:0", "-c:a", "copy",
		"-f", "segment", "-segment_time", strconv.Itoa(seconds), "-reset_timestamps", "1", filepath.Join(dir, "%06d"+audioExtension(j)))
	cmd.Stdin = input

	if err := cmd.Run(); err != nil {
		return "", err
	}
	if input.N != 0 {
		return "", io.ErrUnexpectedEOF
	}

	files, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", io.ErrUnexpectedEOF
	}
	sizes := make([]int64, len(files))
	for i, file := range files {
		info, err := file.Info()
		if err != nil {
			return "", err
		}
		if info.Size() > maxAudioSize {
			return "", tooLarge
		}
		if info.Size() == 0 {
			return "", io.ErrUnexpectedEOF
		}
		sizes[i] = info.Size()
	}

	ids := make([]string, 0, len(files))
	for i, file := range files {
		f, err := os.Open(filepath.Join(dir, file.Name()))
		if err != nil {
			return "", err
		}
		part := audio{title: fmt.Sprintf("%s · %d/%d", a.title, i+1, len(files)), performer: a.performer, size: sizes[i], data: f}
		id, err := upload(ctx, endpoint, j, part)
		f.Close()
		if err != nil {
			return "", err
		}
		ids = append(ids, id)
	}
	return strings.Join(ids, "\n"), nil
}
