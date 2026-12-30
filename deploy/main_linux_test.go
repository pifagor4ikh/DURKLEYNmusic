package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
)

func server(t *testing.T, code int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestVersions(t *testing.T) {
	if !newer("1.10.0", "1.9.9") || newer("2.0.0", "2.0.0") || newer("0.9.0", "1.0.1") {
		t.Fatal("ошибка сравнения версий")
	}
	for _, body := range []string{`{"tag_name":"v1.2.3","draft":true}`, `{"tag_name":"v1.2.3","prerelease":true}`, `{"tag_name":"v1.2.3-rc1"}`, `{"tag_name":"v01.2.3"}`, `{}`} {
		if _, err := latest(server(t, 200, body)); err == nil {
			t.Fatal(body)
		}
	}
}

func TestUpdate(t *testing.T) {
	t.Chdir(t.TempDir())
	url := server(t, 200, `{"tag_name":"v1.1.0"}`)
	s := state{Current: "1.0.0"}
	if err := save(s); err != nil {
		t.Fatal(err)
	}
	var calls []string
	id, queue := "", "busy"
	run := func(v string, args ...string) (string, error) {
		calls = append(calls, args[0]+v)
		switch args[0] {
		case "ps":
			return id, nil
		case "exec":
			return queue, nil
		case "up":
			if v == "1.1.0" {
				return "", errors.New("сбой запуска")
			}
		}
		return "", nil
	}
	if err := update(run, "auto", url); err != nil || len(calls) != 1 {
		t.Fatal("остановленный бот", err, calls)
	}
	id = "bot"
	if err := update(run, "auto", server(t, 503, "")); err == nil || len(calls) != 2 {
		t.Fatal("сбой GitHub", calls)
	}
	if err := update(run, "update", url); err == nil || calls[len(calls)-1] != "exec1.0.0" {
		t.Fatal("занятая очередь", calls)
	}
	queue = "idle"
	calls = nil
	if err := update(run, "auto", url); err == nil || !slices.Equal(calls, []string{"ps1.0.0", "image1.1.0", "pull1.1.0", "image1.1.0", "exec1.0.0", "up1.1.0", "up1.0.0", "exec1.0.0"}) {
		t.Fatal("откат", calls)
	}
	calls = nil
	if err := update(run, "auto", url); err != nil || len(calls) != 1 {
		t.Fatal("повтор сбойного релиза", err, calls)
	}
}

func TestInstallAndRollback(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile(".env", []byte("TEST=1"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(v string, args ...string) (string, error) { return "idle", nil }
	for _, step := range []struct{ action, tag, want string }{{"install", "1.0.0", "1.0.0"}, {"auto", "1.1.0", "1.1.0"}, {"rollback", "1.1.0", "1.0.0"}, {"auto", "1.1.0", "1.0.0"}, {"auto", "1.2.0", "1.2.0"}} {
		if err := update(run, step.action, server(t, 200, `{"tag_name":"v`+step.tag+`"}`)); err != nil {
			t.Fatal(err)
		}
		if s, err := readState(); err != nil || s.Current != step.want {
			t.Fatal(step, s, err)
		}
	}
	if data, err := os.ReadFile(".env"); err != nil || string(data) != "TEST=1" {
		t.Fatal("изменён .env")
	}
}

func TestImageRetention(t *testing.T) {
	t.Chdir(t.TempDir())
	images := map[string]string{"9.0.0": "чужой"}
	used := ""
	offline := false
	fail := false
	run := func(v string, args ...string) (string, error) {
		switch args[0] {
		case "ps":
			return "bot", nil
		case "exec":
			return "idle", nil
		case "pull":
			if offline {
				t.Fatal("загрузка при откате")
			}
			images[v] = "id-" + v
		case "up":
			if images[v] == "" || fail {
				return "", errors.New("сбой запуска")
			}
		case "image":
			if args[len(args)-1] != repository+v {
				t.Fatal(args)
			}
			switch args[1] {
			case "ls":
				return images[v], nil
			case "rm":
				if fail || offline || used == v || !slices.Equal(args, []string{"image", "rm", "--no-prune", repository + v}) {
					t.Fatal(v, args)
				}
				delete(images, v)
			default:
				t.Fatal(args)
			}
		case "container":
			if !slices.Equal(args, []string{"container", "ls", "-aq", "--filter", "ancestor=" + images[v]}) {
				t.Fatal(args)
			}
			if v == used {
				return "другой", nil
			}
		default:
			t.Fatal(args)
		}
		return "", nil
	}
	apply := func(v string) {
		s, _ := readState()
		if err := change(run, s, v, "update"); err != nil {
			t.Fatal(err)
		}
	}
	apply("1.0.0")
	apply("1.1.0")
	apply("1.2.0")
	if len(images) != 3 || images["9.0.0"] != "чужой" || images["1.1.0"] == "" || images["1.2.0"] == "" {
		t.Fatal(images)
	}
	offline = true
	if err := update(run, "rollback", ""); err != nil {
		t.Fatal(err)
	}
	offline = false
	used = "1.2.0"
	apply("1.3.0")
	if images[used] == "" {
		t.Fatal(images)
	}
	used = ""
	fail = true
	s, _ := readState()
	if err := change(run, s, "1.4.0", "update"); err == nil {
		t.Fatal("ожидалась ошибка отката")
	}
	fail = false
	images["1.1.0"] = "ручная замена"
	apply("1.5.0")
	if len(images) != 4 || images["1.1.0"] != "ручная замена" || images["9.0.0"] != "чужой" {
		t.Fatal(images)
	}
}
