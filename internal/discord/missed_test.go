package discord

import (
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/disgoorg/snowflake/v2"
)

func TestMissedLimits(t *testing.T) {
	g := &guild{}
	for range 11 {
		g.items = append(g.items, &request{query: strings.Repeat("🎵", 200)})
	}
	b := &Bot{guilds: map[snowflake.ID]*guild{1: g}}
	for range 5 {
		b.miss(1, strings.Repeat("🎵", 200), "Трек не найден.")
		b.miss(2, "трек", "Трек не найден.")
	}
	if n := len(utf16.Encode([]rune(b.queueText(1)))); n > maxResponse {
		t.Fatal("ответ длиннее лимита", n)
	}
	if n := strings.Count(b.queueText(2), "трек —"); n != maxMissed {
		t.Fatal(n)
	}
	for i := range b.missed[2] {
		b.missed[2][i].at = time.Now().Add(-2 * missedTTL)
	}
	if s := b.queueText(2); s != "Очередь пуста." {
		t.Fatal("показан старый пропуск", s)
	}
	b.miss(1, "новый", "Трек не найден.")
	if _, ok := b.missed[2]; ok {
		t.Fatal("старые пропуски не удалены")
	}
}
