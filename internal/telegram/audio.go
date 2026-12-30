package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

var tooLarge = errors.New("слишком большой файл")

type audio struct {
	title, performer string
	duration         int
	size             int64
	data             io.Reader
}

func openAudio(ctx context.Context, c *youtube.Client, id string) (audio, error) {
	t, err := c.M4A(ctx, id)
	if err != nil {
		return audio{}, err
	}
	title, artist := metadata(t.Title, t.Author)
	return audio{title, artist, int(t.Duration.Seconds()), t.Size, t.Open(ctx)}, nil
}

func metadata(title, channel string) (string, string) {
	artist := strings.TrimSpace(strings.TrimSuffix(channel, " - Topic"))
	for _, sep := range []string{" - ", " – ", " — "} {
		if a, s, ok := strings.Cut(title, sep); ok && strings.TrimSpace(a) != "" && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s), strings.TrimSpace(a)
		}
	}
	return strings.TrimSpace(title), artist
}

func (b *Bot) send(parent context.Context, j job) error {
	path := filepath.Join(b.dir, j.id+".id")
	d := j.delivery
	if d == nil {
		d = &delivery{}
		j.delivery = d
		defer d.clear()
	}
	if d.dir != "" {
		return b.deliver(parent, j, path)
	}
	if d.cached == nil {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			d.cached = strings.Split(string(data), "\n")
		}
	}
	if d.cached != nil {
		if err := b.sendCached(parent, j, path); err != nil || d.cached != nil {
			return err
		}
	}
	if scID.MatchString(j.id) {
		for _, v := range b.recent {
			if v.URL != "" && soundID(v) == j.id {
				return b.sendSoundCloud(parent, j, v, path)
			}
		}
		return errExpired
	}
	var offered []result
	err := b.sources.Do(parent, sendTimeout, func(ctx context.Context, c *youtube.Client) error {
		a, err := b.source(ctx, c, j.id)
		if err != nil {
			return err
		}
		return d.prepare(ctx, j, a)
	}, func(ctx context.Context) error {
		if j.list != "" {
			return youtube.ErrLimited
		}
		var err error
		offered, err = b.offer(ctx, j)
		return err
	})
	if err != nil {
		return err
	}
	if offered != nil {
		return b.buttons(parent, j, soundCloudMenu, offered)
	}
	return b.deliver(parent, j, path)
}

// sendCached сбрасывает cached, если Telegram больше не принимает file_id.
func (b *Bot) sendCached(parent context.Context, j job, path string) error {
	ctx, cancel := context.WithTimeout(parent, sendTimeout)
	defer cancel()
	d := j.delivery
	for d.next < len(d.cached) {
		id := d.cached[d.next]
		_, err := b.api.SendAudio(ctx, &tg.SendAudioParams{ChatID: j.chat, MessageThreadID: j.thread, Audio: &models.InputFileString{Data: id}})
		if err == nil {
			d.next++
			continue
		}
		reason := strings.ToLower(err.Error())
		if !errors.Is(err, tg.ErrorBadRequest) || !(strings.Contains(reason, "file identifier") || strings.Contains(reason, "file_id") || strings.Contains(reason, "file reference")) {
			return err
		}
		// Не отправляем уже доставленные части повторно при сбое в середине.
		os.Remove(path)
		if d.next > 0 {
			return err
		}
		d.cached = nil
	}
	return nil
}

const blockedMessage = "Бот не может отправлять музыку в этот чат. Попросите администратора проверить права бота и открыта ли тема."

// Причины отказа, которые относятся ко всему чату, а не к одному файлу.
var chatErrors = regexp.MustCompile(`(?i)not enough rights|no rights to send|chat not found|chat_(write|restricted|admin_required|send_\w+_forbidden)|topic_(closed|deleted)|message thread not found|upgraded to a supergroup|peer_id_invalid`)

// chatBlocked отличает запрет отправки в чат от ошибки одного трека.
func chatBlocked(err error) bool {
	var migrated *tg.MigrateError
	return errors.Is(err, tg.ErrorForbidden) || errors.As(err, &migrated) ||
		errors.Is(err, tg.ErrorBadRequest) && chatErrors.MatchString(err.Error())
}

var errExpired = errors.New("устаревшая кнопка")

func (b *Bot) sendSoundCloud(parent context.Context, j job, v music.Candidate, path string) error {
	if err := os.MkdirAll(".tmp", 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(".tmp", tempPrefix+"*.part")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	err = b.sources.Do(parent, sendTimeout, nil, func(ctx context.Context) error {
		size, err := music.SoundCloudMP3(ctx, v, f, maxSourceSize)
		if err != nil {
			return err
		}
		title, artist := metadata(v.Title, v.Artist)
		return j.delivery.prepare(ctx, j, audio{title, artist, int(v.Duration), size, f})
	})
	if err != nil {
		return err
	}
	return b.deliver(parent, j, path)
}

// deliver отправляет готовые файлы. Очередь источников в это время свободна.
func (b *Bot) deliver(parent context.Context, j job, path string) error {
	ctx, cancel := context.WithTimeout(parent, sendTimeout)
	defer cancel()
	id, err := sendParts(ctx, b.endpoint+"/bot"+b.api.Token()+"/sendAudio", j)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(id), 0600); err != nil {
		slog.Warn("не удалось сохранить file_id")
	}
	return nil
}

// В go-telegram/bot v1.33.0 отправка файла собирает весь запрос в памяти.
// Храним только поля формы и границы, между ними читаем звук по частям.
func upload(ctx context.Context, endpoint string, j job, a audio) (string, error) {
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	form.WriteField("chat_id", strconv.FormatInt(j.chat, 10))
	if j.thread != 0 {
		form.WriteField("message_thread_id", strconv.Itoa(j.thread))
	}
	form.WriteField("title", a.title)
	form.WriteField("performer", a.performer)
	if a.duration > 0 {
		form.WriteField("duration", strconv.Itoa(a.duration))
	}
	ext := audioExtension(j)
	if _, err := form.CreateFormFile("audio", j.id+ext); err != nil {
		return "", err
	}
	split := buf.Len()
	if err := form.Close(); err != nil {
		return "", err
	}
	body := io.MultiReader(bytes.NewReader(buf.Bytes()[:split]), io.LimitReader(a.data, a.size), bytes.NewReader(buf.Bytes()[split:]))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return "", err
	}
	req.ContentLength = int64(buf.Len()) + a.size
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var reply struct {
		OK          bool
		Code        int `json:"error_code"`
		Description string
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		}
		Result struct {
			Audio struct {
				FileID string `json:"file_id"`
			}
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&reply); err != nil {
		return "", err
	}
	if reply.Code == http.StatusTooManyRequests {
		return "", &tg.TooManyRequestsError{Message: "Telegram ограничил отправку", RetryAfter: reply.Parameters.RetryAfter}
	}
	if reply.Code == http.StatusForbidden {
		return "", tg.ErrorForbidden
	}
	if reply.Code == http.StatusBadRequest {
		return "", fmt.Errorf("%w, %s", tg.ErrorBadRequest, reply.Description)
	}
	if !reply.OK || reply.Result.Audio.FileID == "" {
		return "", errors.New("Telegram не принял аудио")
	}
	return reply.Result.Audio.FileID, nil
}
