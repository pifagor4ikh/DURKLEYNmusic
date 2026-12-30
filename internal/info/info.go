// Package info содержит общие ответы для Discord и Telegram.
package info

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"time"
)

const About = `DURKLEYNmusic — музыкальный бот для Discord и Telegram.
Авторы — pifagor4ikh, endercodezz и участники проекта.
Лицензия MIT
https://github.com/pifagor4ikh/DURKLEYNmusic`
const Denied = "Команда доступна только администратору бота."

var started = time.Now()

type Admin uint64

func ParseAdmin(raw string) (Admin, error) {
	if raw == "" {
		return 0, nil
	}
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || id == 0 {
		return 0, errors.New("нужен положительный числовой ID")
	}
	return Admin(id), nil
}

func (a Admin) Status(user uint64) string {
	if a == 0 || uint64(a) != user {
		return Denied
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	ram := "нет данных"
	if bytes := resident(); bytes > 0 {
		ram = mib(bytes)
	}
	return fmt.Sprintf(`Время работы — %s
ОЗУ процесса — %s
Куча Go — %s
Горутин — %d
Сборок мусора — %d
%s · %s/%s`, time.Since(started).Truncate(time.Second), ram, mib(m.HeapAlloc),
		runtime.NumGoroutine(), m.NumGC, runtime.Version(), runtime.GOOS, runtime.GOARCH)
}

func mib(n uint64) string { return fmt.Sprintf("%.1f МиБ", float64(n)/(1<<20)) }
