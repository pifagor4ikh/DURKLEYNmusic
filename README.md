# DURKLEYNmusic

Бот, который ищет музыку по названию.

- **Discord:** заходит в голосовой канал и включает трек.
- **Telegram:** присылает трек файлом в чат.

Сейчас готова первая проба для Discord: бот играет трек по ссылке на YouTube. Поиска и Telegram пока нет. Что дальше — в [плане](ROADMAP.md).

## Запуск

Нужен [Go](https://go.dev/dl/) 1.26.3 или новее.

1. Скопируйте `.env.example` в `.env` и впишите `DISCORD_TOKEN`.
2. Запустите бота: `go run .`
3. Откройте ссылку из журнала и добавьте бота на свой сервер.

Команды: `/play <ссылка>` включает трек, `/stop` останавливает и выводит бота из канала.

## Стек

Go: бот будет работать на сервере, поэтому главное — тратить мало памяти.

- [disgo](https://github.com/disgoorg/disgo) и [godave](https://github.com/disgoorg/godave) — Discord и голосовые каналы;
- [go-telegram/bot](https://github.com/go-telegram/bot) — Telegram;
- [kkdai/youtube](https://github.com/kkdai/youtube) — загрузка треков с YouTube;
- [yt-dlp](https://github.com/yt-dlp/yt-dlp) — запасной вариант, если основной способ сломается;
- [FFmpeg](https://ffmpeg.org) — обработка звука.

## Похожие проекты

Большинство музыкальных ботов для Discord работает через [Lavalink](https://github.com/lavalink-devs/Lavalink) — отдельный сервер на Java. Нам хватит одной программы, а удачные решения берём из его библиотек [youtube-source](https://github.com/lavalink-devs/youtube-source) и [lavaplayer](https://github.com/lavalink-devs/lavaplayer). Подробнее — в [плане](ROADMAP.md#что-смотрели-у-других).

## Лицензия

[MIT](LICENSE)
