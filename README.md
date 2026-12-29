# DURKLEYNmusic

Бот, который ищет музыку по названию.

- **Discord:** заходит в голосовой канал и включает трек.
- **Telegram:** присылает трек файлом в чат.

Кода пока нет, проект только начинается.

## Стек

Python. Для него есть всё нужное:

- [discord.py](https://github.com/Rapptz/discord.py) — Discord и голосовые каналы;
- [aiogram](https://github.com/aiogram/aiogram) — Telegram;
- [yt-dlp](https://github.com/yt-dlp/yt-dlp) — поиск и загрузка треков;
- [FFmpeg](https://ffmpeg.org) — обработка звука.

Go и Rust быстрее, но здесь скорость упирается в сеть и FFmpeg, а yt-dlp написан на Python и подключается напрямую.

## Лицензия

[MIT](LICENSE)
