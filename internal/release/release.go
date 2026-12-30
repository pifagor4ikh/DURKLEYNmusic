// Package release хранит версию сборки и координирует замену контейнера.
package release

import (
	_ "embed"
	"os"
	"strings"
	"sync"
	"time"
)

//go:embed VERSION
var version string

var Version = strings.TrimSpace(version)

const Updating = "Бот обновляется. Повторите запрос через минуту."

// Вне Docker файлы состояния не нужны.
var ReadyFile string

var jobs struct {
	sync.Mutex
	count int
}

// Begin резервирует работу до помещения в очередь. Установщик сначала
// ставит паузу, затем проверяет занятость. Бот делает это в обратном порядке.
func Begin() bool {
	if ReadyFile == "" {
		return true
	}
	jobs.Lock()
	defer jobs.Unlock()
	if jobs.count == 0 {
		if err := os.WriteFile(ReadyFile+".busy", nil, 0600); err != nil {
			return false
		}
	}
	if f, err := os.Stat(ReadyFile + ".pause"); err == nil && time.Since(f.ModTime()) < 3*time.Minute {
		if jobs.count == 0 {
			os.Remove(ReadyFile + ".busy")
		}
		return false
	}
	jobs.count++
	return true
}

func End() {
	if ReadyFile == "" {
		return
	}
	jobs.Lock()
	defer jobs.Unlock()
	jobs.count--
	if jobs.count == 0 {
		os.Remove(ReadyFile + ".busy")
	}
}
