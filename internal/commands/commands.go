// Package commands задаёт команды обеих платформ и общие ответы.
package commands

import (
	"fmt"
	"strings"

	"github.com/pifagor4ikh/DURKLEYNmusic/internal/info"
	"github.com/pifagor4ikh/DURKLEYNmusic/internal/release"
)

type Platform uint8

const (
	Discord Platform = 1 << iota
	Telegram
	both = Discord | Telegram
)

const (
	Play   = "play"
	Skip   = "skip"
	Stop   = "stop"
	Queue  = "queue"
	Search = "search"
	Album  = "album"
	Start  = "start"
	Help   = "help"
	About  = "about"
	Status = "status"
)

type Command struct {
	Name, Description string
	platforms         Platform
	Private           bool
	Links             bool
	reply             func(Platform, info.Admin, uint64) string
}

var catalog = []Command{
	{Name: Play, Description: "Включить трек или добавить его в очередь", platforms: Discord},
	{Name: Skip, Description: "Пропустить текущий трек", platforms: Discord},
	{Name: Stop, Description: "Остановить музыку и выйти из канала", platforms: Discord},
	{Name: Queue, Description: "Показать очередь сервера", platforms: Discord},
	{Name: Search, Description: "Название трека или ссылка на плейлист YouTube", platforms: Telegram},
	{Name: Album, Description: "Найти альбом по названию и получить треки отдельными файлами", platforms: Telegram},
	{Name: Start, Description: "Начать работу", platforms: Telegram},
	{Name: Help, Description: "Показать команды", platforms: both},
	{Name: About, Description: "Репозиторий и авторы бота", platforms: both, Links: true, reply: about},
	{Name: Status, Description: "Статистика для администратора бота", platforms: both, Private: true,
		reply: func(_ Platform, a info.Admin, id uint64) string { return a.Status(id) }},
}

func List(p Platform) []Command {
	var list []Command
	for _, c := range catalog {
		if c.platforms&p != 0 {
			list = append(list, c)
		}
	}
	return list
}

func Lookup(p Platform, name string) (Command, bool) {
	for _, c := range catalog {
		if c.platforms&p != 0 && c.Name == name {
			return c, true
		}
	}
	return Command{}, false
}

func (c Command) GuildOnly() bool { return c.platforms == Discord }

// Reply обрабатывает общие команды. Музыкой управляет соответствующий бот.
func (c Command) Reply(p Platform, admin info.Admin, user uint64) (string, bool) {
	if c.Name == Help || c.Name == Start {
		return HelpText(p), true
	}
	if c.reply == nil {
		return "", false
	}
	return c.reply(p, admin, user), true
}

func HelpText(p Platform) string {
	var s strings.Builder
	if p == Discord {
		s.WriteString("🎵 **Команды DURKLEYNmusic**\nЗайди в голосовой канал и укажи в `/play` название трека или ссылку на YouTube.\n")
	} else {
		s.WriteString("В личном чате можно отправить название трека или ссылку на плейлист без команды.\n")
	}
	for _, c := range List(p) {
		if c.Name != Start && c.Name != Help {
			name := "/" + c.Name
			if p == Discord {
				name = "`" + name + "`"
			}
			fmt.Fprintf(&s, "\n%s — %s", name, c.Description)
		}
	}
	return s.String()
}

const repository = "https://github.com/pifagor4ikh/DURKLEYNmusic"

func about(p Platform, _ info.Admin, _ uint64) string {
	bold, link := "**%s**", "[%s](<%s>)"
	if p == Telegram {
		bold, link = "<b>%s</b>", `<a href="%[2]s">%[1]s</a>`
	}
	href := func(label, url string) string { return fmt.Sprintf(link, label, url) }
	return "🎵 " + fmt.Sprintf(bold, href("DURKLEYNmusic", repository)) + " v" + release.Version +
		"\nМузыкальный бот для Discord и Telegram\n\n" +
		fmt.Sprintf(bold, "Авторы") + "  " + href("pifagor4ikh", "https://github.com/pifagor4ikh") + " и " + href("endercodezz", "https://github.com/endercodezz") +
		"\n" + href("Репозиторий на GitHub", repository) + "  ·  " + href("Лицензия Apache 2.0", repository+"/blob/main/LICENSE") +
		"\n\n© 2026–2027 DURKLEYNmusic"
}
