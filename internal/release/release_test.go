package release

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReservation(t *testing.T) {
	ReadyFile = filepath.Join(t.TempDir(), "ready")
	defer func() { ReadyFile = "" }()
	if !Begin() || !Begin() {
		t.Fatal("не удалось принять задания")
	}
	End()
	if _, err := os.Stat(ReadyFile + ".busy"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ReadyFile+".pause", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if Begin() {
		t.Fatal("принято задание во время замены")
	}
	End()
	if Begin() {
		t.Fatal("пауза сброшена до замены")
	}
	if _, err := os.Stat(ReadyFile + ".busy"); !os.IsNotExist(err) {
		t.Fatal("осталась отметка занятости")
	}
}
