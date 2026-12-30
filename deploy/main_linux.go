// Команда durkleyn управляет одной установкой Docker Compose на хосте.
package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	dir = "/opt/durkleynmusic"
	api = "https://api.github.com/repos/pifagor4ikh/DURKLEYNmusic/releases/latest"
)

//go:embed compose.yaml
var composeFile []byte

//go:embed durkleyn-update.service
var service []byte

//go:embed durkleyn-update.timer
var timer []byte

var stable = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

func newer(a, b string) bool {
	if !stable.MatchString(a) || !stable.MatchString(b) {
		return false
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range x {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}

func latest(url string) (string, error) {
	client := http.Client{Timeout: 15 * time.Second}
	res, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub Releases: %s", res.Status)
	}
	var r struct {
		Tag               string `json:"tag_name"`
		Draft, Prerelease bool
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&r); err != nil {
		return "", err
	}
	v, ok := strings.CutPrefix(r.Tag, "v")
	if !ok || r.Draft || r.Prerelease || !stable.MatchString(v) {
		return "", errors.New("нет стабильного релиза vX.Y.Z")
	}
	return v, nil
}

type state struct {
	Current, Previous, Skip string
	Images                  map[string]string `json:",omitempty"`
}

func readState() (state, error) {
	var s state
	data, err := os.ReadFile("release.json")
	if err != nil {
		return s, err
	}
	if json.Unmarshal(data, &s) != nil || !stable.MatchString(s.Current) || s.Previous != "" && !stable.MatchString(s.Previous) || s.Skip != "" && !stable.MatchString(s.Skip) {
		return s, errors.New("повреждён release.json")
	}
	return s, nil
}

func save(s state) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err = os.WriteFile("release.json.new", data, 0600); err != nil {
		return err
	}
	return os.Rename("release.json.new", "release.json")
}

type composeFunc func(version string, args ...string) (string, error)

func compose(version string, args ...string) (string, error) {
	if args[0] != "image" && args[0] != "container" {
		args = append([]string{"compose", "--env-file", "/dev/null"}, args...)
	}
	cmd := exec.Command("docker", args...)
	cmd.Env = append(os.Environ(), "DURKLEYN_VERSION="+version)
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	return strings.TrimSpace(string(data)), err
}

func up(run composeFunc, v string) error {
	_, err := run(v, "up", "-d", "--pull", "never", "--wait", "--wait-timeout", "100", "bot")
	return err
}

// Пауза закрывает приём новых заданий только на время смены контейнера.
const pause = `cd /app/.tmp && touch ready.pause || exit 1
if test -f ready.busy; then rm -f ready.pause; echo busy; else echo idle; fi`

const repository = "ghcr.io/pifagor4ikh/durkleynmusic:"

func imageID(run composeFunc, v string) (string, error) {
	return run(v, "image", "ls", "--no-trunc", "--quiet", repository+v)
}

// Удаляем только свои теги. При смене владельца тега или ошибке Docker
// безопаснее оставить образ на диске. Учитываем и остановленные контейнеры.
func (s *state) cleanup(run composeFunc) {
	before := len(s.Images)
	for v, id := range s.Images {
		if !stable.MatchString(v) || v == s.Current || v == s.Previous || id == "" {
			continue
		}
		actual, err := imageID(run, v)
		if err != nil {
			continue
		}
		if actual != id {
			delete(s.Images, v)
			continue
		}
		used, err := run(v, "container", "ls", "-aq", "--filter", "ancestor="+id)
		if err != nil || used != "" {
			continue
		}
		if _, err := run(v, "image", "rm", "--no-prune", repository+v); err == nil {
			delete(s.Images, v)
		}
	}
	if len(s.Images) != before {
		if err := save(*s); err != nil {
			fmt.Fprintln(os.Stderr, "Не удалось сохранить список образов:", err)
		}
	}
}

func change(run composeFunc, s state, target, action string) error {
	if action != "rollback" {
		before, lookupErr := imageID(run, target)
		if _, err := run(target, "pull", "bot"); err != nil {
			return fmt.Errorf("загрузка образа %s: %w", target, err)
		}
		if id, err := imageID(run, target); err == nil && id != "" && lookupErr == nil && before != id {
			if s.Images == nil {
				s.Images = make(map[string]string)
			}
			s.Images[target] = id
			if s.Current != "" {
				if err := save(s); err != nil {
					return err
				}
			}
		}
	}
	if s.Current != "" {
		deadline := time.Now().Add(20 * time.Minute)
		for {
			result, err := run(s.Current, "exec", "-T", "bot", "sh", "-ec", pause)
			if err != nil {
				return fmt.Errorf("проверка очереди: %w", err)
			}
			if result == "idle" {
				break
			}
			if result != "busy" {
				return errors.New("неизвестное состояние очереди")
			}
			if action != "auto" {
				return errors.New("бот занят, повторите после завершения очереди")
			}
			if time.Now().After(deadline) {
				fmt.Println("Очередь занята, обновление отложено до следующей проверки")
				return nil
			}
			time.Sleep(30 * time.Second)
		}
	}
	next := state{Current: target, Previous: s.Current, Images: s.Images}
	if action == "rollback" {
		next.Skip = s.Current
	}
	err := up(run, target)
	if err == nil {
		err = save(next)
	}
	if err == nil {
		if action != "rollback" {
			next.cleanup(run)
		}
		fmt.Println("Запущена версия", target)
		return nil
	}
	if s.Current == "" {
		_, stopErr := run(target, "stop", "bot")
		return errors.Join(err, stopErr)
	}
	if restore := up(run, s.Current); restore != nil {
		return fmt.Errorf("ошибка запуска %s: %v, ошибка отката на %s: %w", target, err, s.Current, restore)
	}
	_, clearErr := run(s.Current, "exec", "-T", "bot", "rm", "-f", "/app/.tmp/ready.pause")
	s.Skip = target
	return errors.Join(fmt.Errorf("запуск %s не удался, восстановлена %s: %w", target, s.Current, err), clearErr, save(s))
}

func update(run composeFunc, action, url string) error {
	s, err := readState()
	if action == "install" && errors.Is(err, os.ErrNotExist) {
		v, err := latest(url)
		if err != nil {
			return err
		}
		if _, err = os.Stat(".env"); err != nil {
			return err
		}
		if existing, readErr := os.ReadFile("compose.yaml"); readErr == nil && string(existing) != string(composeFile) {
			return errors.New("в каталоге уже есть другой compose.yaml")
		} else if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
			return readErr
		}
		if err = os.WriteFile("compose.yaml", composeFile, 0644); err != nil {
			return err
		}
		return change(run, state{}, v, action)
	}
	if err != nil {
		return err
	}
	if action == "install" {
		return nil
	}
	if action == "start" {
		return up(run, s.Current)
	}
	if action == "stop" {
		_, err := run(s.Current, "stop", "bot")
		return err
	}
	if action == "version" {
		fmt.Println("Установлена", s.Current)
		v, err := latest(url)
		if err == nil {
			fmt.Println("Доступна", v)
		}
		return err
	}
	id, err := run(s.Current, "ps", "--status", "running", "-q", "bot")
	if err != nil {
		return err
	}
	if id == "" {
		fmt.Println("Бот остановлен, обновление пропущено")
		return nil
	}
	if action == "rollback" {
		if s.Previous == "" {
			return errors.New("нет предыдущей версии")
		}
		return change(run, s, s.Previous, action)
	}
	v, err := latest(url)
	if err != nil {
		return err
	}
	if !newer(v, s.Current) || action == "auto" && v == s.Skip {
		fmt.Println("Обновление пропущено, установлена", s.Current)
		return nil
	}
	return change(run, s, v, action)
}

func execute(action string) error {
	if err := os.Chdir(dir); err != nil {
		return err
	}
	lock, err := os.Open(".")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("блокировка обновления: %w", err)
	}
	if err = update(compose, action, api); err != nil || action != "install" {
		return err
	}
	for name, data := range map[string][]byte{"service": service, "timer": timer} {
		if err = os.WriteFile("/etc/systemd/system/durkleyn-update."+name, data, 0644); err != nil {
			return err
		}
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", "durkleyn-update.timer"}} {
		cmd := exec.Command("systemctl", args...)
		cmd.Stderr = os.Stderr
		if err = cmd.Run(); err != nil {
			return err
		}
	}
	return nil
}

func main() {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "install", "version", "update", "rollback", "auto", "start", "stop":
			if err := execute(os.Args[1]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
	}
	fmt.Fprintln(os.Stderr, "Использование: durkleyn install|version|update|rollback|start|stop")
	os.Exit(2)
}
