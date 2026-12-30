package telegram

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	tg "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
)

func TestCommandMenu(t *testing.T) {
	menus := map[string][]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var scope struct {
			Type string
			Chat int64 `json:"chat_id"`
		}
		var list []models.BotCommand
		if filepath.Base(r.URL.Path) != "setMyCommands" || json.Unmarshal([]byte(r.FormValue("scope")), &scope) != nil || json.Unmarshal([]byte(r.FormValue("commands")), &list) != nil {
			t.Error("неверный запрос", r.URL.Path, r.Form)
		}
		var names []string
		for _, c := range list {
			if c.Description == "" || len([]rune(c.Description)) > 256 {
				t.Error("неверное описание", c)
			}
			names = append(names, c.Command)
		}
		menus[fmt.Sprint(scope.Type, scope.Chat)] = names
		// Отказ для одного чата не должен мешать остальным.
		if scope.Type == "all_private_chats" {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request"}`)
			return
		}
		fmt.Fprint(w, `{"ok":true,"result":true}`)
	}))
	defer srv.Close()
	api, err := tg.New("123:test", tg.WithServerURL(srv.URL), tg.WithSkipGetMe())
	if err != nil {
		t.Fatal(err)
	}
	(&Bot{api: api, admin: 7}).setMenu(t.Context())
	common := []string{"search", "album", "help", "about"}
	if len(menus) != 3 || !slices.Equal(menus["all_private_chats0"], common) || !slices.Equal(menus["all_group_chats0"], common) || !slices.Equal(menus["chat7"], append(common, "status")) {
		t.Fatal(menus)
	}
	clear(menus)
	(&Bot{api: api}).setMenu(t.Context())
	if len(menus) != 2 {
		t.Fatal("меню администратора без администратора", menus)
	}
}
