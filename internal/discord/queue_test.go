package discord

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/cache"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/voice"
	"github.com/disgoorg/snowflake/v2"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/music"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/release"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/youtube"
)

type fakeVoice struct {
	voice.Manager
	conn *fakeConn
}

func (v fakeVoice) GetConn(snowflake.ID) voice.Conn { return v.conn }

type fakeConn struct {
	voice.Conn
	channel snowflake.ID
	streams chan voice.OpusFrameProvider
	closed  chan struct{}
}

func (c *fakeConn) ChannelID() *snowflake.ID                       { return &c.channel }
func (c *fakeConn) SetOpusFrameProvider(p voice.OpusFrameProvider) { c.streams <- p }
func (c *fakeConn) Close(context.Context)                          { close(c.closed) }

type fakeLibrary struct {
	path  string
	calls chan string
}

func (f fakeLibrary) Track(ctx context.Context, q string, rate int) (*music.Track, error) {
	if rate != 64000 {
		return nil, youtube.ErrNoAudio
	}
	f.calls <- q
	switch q {
	case "ожидание":
		<-ctx.Done()
		return nil, ctx.Err()
	case "ошибка":
		return nil, youtube.ErrNotFound
	}
	file, err := os.Open(f.path)
	if err != nil {
		return nil, err
	}
	tr := &music.Track{File: file}
	tr.Title = q
	return tr, nil
}

func receive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("нет ответа")
		var zero T
		return zero
	}
}

func testBot(t *testing.T) (*Bot, *fakeConn, chan string) {
	f, err := os.CreateTemp(t.TempDir(), "audio")
	if err != nil {
		t.Fatal(err)
	}
	// Один синтетический кадр в контейнере WebM.
	_, err = f.Write([]byte{0x1F, 0x43, 0xB6, 0x75, 0xFF, 0xA3, 0x86, 0x81, 0, 0, 0x80, 0xFC, 1})
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	calls := make(chan string, 16)
	conn := &fakeConn{channel: 7, streams: make(chan voice.OpusFrameProvider, 4), closed: make(chan struct{})}
	caches := cache.New(cache.WithCaches(cache.FlagVoiceStates, cache.FlagChannels, cache.FlagMembers))
	caches.AddVoiceState(discord.VoiceState{GuildID: 1, UserID: 2, ChannelID: &conn.channel})
	b := &Bot{client: &bot.Client{Caches: caches, VoiceManager: fakeVoice{conn: conn}, ApplicationID: 9}, library: fakeLibrary{f.Name(), calls}, guilds: map[snowflake.ID]*guild{}}
	t.Cleanup(func() {
		b.mu.Lock()
		for _, g := range b.guilds {
			g.clear()
		}
		b.mu.Unlock()
		b.workers.Wait()
	})
	return b, conn, calls
}

func TestQueueAdvances(t *testing.T) {
	b, c, calls := testBot(t)
	if got := b.control(1, 2, "play", "один"); !strings.Contains(got, "Играет") {
		t.Fatal(got)
	}
	first := receive(t, c.streams)
	for _, name := range []string{"ошибка", "два", "три"} {
		b.control(1, 2, "play", name)
	}
	if s := b.control(1, 2, "queue", ""); !strings.Contains(s, "2. два") {
		t.Fatal(s)
	}
	finish(t, first)
	receive(t, c.streams)
	b.control(1, 2, "skip", "")
	last := receive(t, c.streams)
	for _, want := range []string{"один", "ошибка", "два", "три"} {
		if got := receive(t, calls); got != want {
			t.Fatal(got)
		}
	}
	finish(t, last)
	receive(t, c.closed)
	b.workers.Wait()
	if len(b.guilds) != 0 {
		t.Fatal("осталась очередь")
	}
}

func finish(t *testing.T, first voice.OpusFrameProvider) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		if _, err := first.ProvideOpusFrame(); err == io.EOF {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("нет конца трека")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestEmptyChannelCancelsDownload(t *testing.T) {
	b, c, calls := testBot(t)
	reply := make(chan string, 1)
	go func() { reply <- b.control(1, 2, "play", "ожидание") }()
	receive(t, calls)
	b.control(1, 2, "play", "дальше")
	caches := b.client.Caches
	caches.AddMember(discord.Member{GuildID: 1, User: discord.User{ID: 3, Bot: true}})
	caches.AddVoiceState(discord.VoiceState{GuildID: 1, UserID: 3, ChannelID: &c.channel})
	old, _ := caches.RemoveVoiceState(1, 2)
	b.onVoiceUpdate(&events.GuildVoiceStateUpdate{GenericGuildVoiceState: &events.GenericGuildVoiceState{VoiceState: discord.VoiceState{GuildID: 1, UserID: 2}}, OldVoiceState: old})
	receive(t, c.closed)
	if len(calls) != 0 || !strings.Contains(receive(t, reply), "отменена") {
		t.Fatal("не отменена загрузка")
	}
}

func TestSkipLoadingThenStop(t *testing.T) {
	b, c, calls := testBot(t)
	reply := make(chan string, 1)
	go func() { reply <- b.control(1, 2, "play", "ожидание") }()
	receive(t, calls)
	b.control(1, 2, "play", "следующий")
	b.control(1, 2, "play", "последний")
	b.control(1, 2, "skip", "")
	if receive(t, reply) != "Загрузка отменена." || receive(t, calls) != "следующий" {
		t.Fatal("не пропущена загрузка")
	}
	receive(t, c.streams)
	b.control(1, 2, "stop", "")
	receive(t, c.closed)
	if len(calls) != 0 {
		t.Fatal("после остановки началась загрузка")
	}
}

func TestSkipBeforeWorkerStarts(t *testing.T) {
	b, c, calls := testBot(t)
	b.mu.Lock()
	_, wait := b.command(1, 7, "play", "первый")
	b.command(1, 7, "skip", "")
	b.mu.Unlock()
	if receive(t, wait) == "" {
		t.Fatal("нет ответа")
	}
	receive(t, c.closed)
	if len(calls) > 0 {
		t.Fatal("началась загрузка")
	}
}

func TestLimitOnlyBlocksPlay(t *testing.T) {
	b, c, _ := testBot(t)
	b.control(1, 2, "play", "первый")
	receive(t, c.streams)
	for range 9 {
		if !strings.Contains(b.control(1, 2, "play", "далее"), "Добавил") {
			t.Fatal("раннее ограничение")
		}
	}
	if b.control(1, 2, "play", "лишний") != music.UserLimitMessage {
		t.Fatal("запрос сверх лимита")
	}
	if !strings.Contains(b.control(1, 2, "queue", ""), "первый") ||
		!strings.Contains(b.control(1, 2, "skip", ""), "Пропустил") ||
		!strings.Contains(b.control(1, 2, "stop", ""), "Остановил") {
		t.Fatal("лимит блокирует управление")
	}
	receive(t, c.closed)
}

func TestIndependentQueues(t *testing.T) {
	b := &Bot{guilds: map[snowflake.ID]*guild{1: {channel: 3}, 2: {channel: 4}}}
	for range 14 {
		b.command(1, 3, "play", strings.Repeat("я", 200))
	}
	b.command(2, 4, "play", "второй сервер")
	b.command(1, 4, "stop", "")
	if len(b.guilds[1].items) != 11 || len([]rune(b.guilds[1].list())) > 1000 {
		t.Fatal("ограничение очереди")
	}
	b.command(1, 3, "stop", "")
	if len(b.guilds[1].items) != 0 || len(b.guilds[2].items) != 1 {
		t.Fatal("очереди не изолированы")
	}
}

func TestProviderClose(t *testing.T) {
	for _, name := range []string{"закрытие", "пропуск"} {
		t.Run(name, func(t *testing.T) {
			old := release.ReadyFile
			release.ReadyFile = filepath.Join(t.TempDir(), "ready")
			t.Cleanup(func() { release.ReadyFile = old })
			b, c, _ := testBot(t)
			b.control(1, 2, "play", "один")
			stream := receive(t, c.streams)
			if _, err := os.Stat(release.ReadyFile + ".busy"); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() { stream.Close(); close(done) }()
			if name == "пропуск" {
				b.control(1, 2, "skip", "")
			}
			receive(t, done)
			receive(t, c.closed)
			b.workers.Wait()
			if _, err := os.Stat(release.ReadyFile + ".busy"); !os.IsNotExist(err) || len(b.guilds) != 0 {
				t.Fatal("очередь не освобождена", err)
			}
		})
	}
}

func TestQueueShowsMissedTracks(t *testing.T) {
	b, c, _ := testBot(t)
	b.control(1, 2, "play", "один")
	first := receive(t, c.streams)
	b.control(1, 2, "play", "ошибка")
	b.control(1, 2, "play", "два")
	finish(t, first)
	receive(t, c.streams)
	const want = "ошибка — Трек не найден."
	if s := b.control(1, 2, "queue", ""); !strings.Contains(s, "Играет: два") || !strings.Contains(s, want) {
		t.Fatal(s)
	}
	b.control(1, 2, "skip", "")
	receive(t, c.closed)
	b.workers.Wait()
	// Пропуск виден и после конца очереди, ручной /skip в список не попадает.
	s := b.control(1, 2, "queue", "")
	if !strings.Contains(s, "Очередь пуста.") || !strings.Contains(s, want) || strings.Contains(s, "два") {
		t.Fatal(s)
	}
	if s := b.control(5, 2, "queue", ""); s != "Очередь пуста." {
		t.Fatal("пропуск виден на другом сервере", s)
	}
}
