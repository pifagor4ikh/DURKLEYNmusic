package commands

import (
	"strings"
	"testing"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/info"
)

func TestSharedCommands(t *testing.T) {
	for _, p := range []Platform{Discord, Telegram} {
		about, ok := Lookup(p, "about")
		if !ok || about.Private || !about.Links {
			t.Fatal("неверные настройки /about")
		}
		text, ok := about.Reply(p, 0, 42)
		if !ok {
			t.Fatal("нет ответа /about")
		}
		if !strings.Contains(text, "© 2026–2027 DURKLEYNmusic") {
			t.Fatal("в /about нет годов проекта")
		}
		for _, link := range []string{repository, "https://github.com/endercodezz", "https://github.com/pifagor4ikh", repository + "/blob/main/LICENSE"} {
			fragment := "](<" + link + ">)"
			if p == Telegram {
				fragment = `href="` + link + `"`
			}
			if !strings.Contains(text, fragment) {
				t.Fatal(text)
			}
		}
		status, ok := Lookup(p, "status")
		if !ok || !status.Private || status.Links {
			t.Fatal("неверные настройки /status")
		}
		if msg, ok := status.Reply(p, 42, 43); !ok || msg != info.Denied {
			t.Fatal(msg)
		}
		if msg, ok := status.Reply(p, 42, 42); !ok || !strings.Contains(msg, "ОЗУ процесса") {
			t.Fatal(msg)
		}
	}
}

func TestPlatformCommands(t *testing.T) {
	if _, ok := Lookup(Telegram, Play); ok {
		t.Fatal("голосовая команда в Telegram")
	}
	if _, ok := Lookup(Discord, Search); ok {
		t.Fatal("команда Telegram в Discord")
	}
	for _, p := range []Platform{Discord, Telegram} {
		c, ok := Lookup(p, Help)
		if !ok || c.Private {
			t.Fatal("нет общедоступной справки")
		}
		help, handled := c.Reply(p, 0, 1)
		if !handled || strings.Contains(help, "/search") != (p == Telegram) || strings.Contains(help, "/play") != (p == Discord) {
			t.Fatal(help)
		}
		for _, cmd := range List(p) {
			if cmd.Name != Start && cmd.Name != Help && (!strings.Contains(help, "/"+cmd.Name) || !strings.Contains(help, cmd.Description)) {
				t.Fatal(help)
			}
		}
	}
}
