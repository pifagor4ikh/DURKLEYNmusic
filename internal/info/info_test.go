package info

import (
	"runtime"
	"strings"
	"testing"
)

func TestAccess(t *testing.T) {
	for _, raw := range []string{"0", "-1", "1.2", "abc", "18446744073709551616"} {
		if _, err := ParseAdmin(raw); err == nil {
			t.Fatal(raw)
		}
	}
	disabled, err := ParseAdmin("")
	if err != nil || disabled.Status(0) != Denied || disabled.Status(1) != Denied {
		t.Fatal("доступ без ID")
	}
	const id = 1234567890123456789
	a, err := ParseAdmin("1234567890123456789")
	if err != nil || a.Status(id+1) != Denied {
		t.Fatal("проверка ID")
	}
	got := a.Status(id)
	if !strings.Contains(got, "ОЗУ процесса") || !strings.Contains(got, "Горутин") {
		t.Fatal(got)
	}
	if (runtime.GOOS == "linux" || runtime.GOOS == "windows") && resident() == 0 {
		t.Fatal("нет замера ОЗУ")
	}
	if !strings.Contains(About, "github.com/pifagor4ikh/DURKLEYNmusic") || !strings.Contains(About, "endercodezz") {
		t.Fatal(About)
	}
}
