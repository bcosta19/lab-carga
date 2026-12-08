package notify

import (
	"testing"
	"time"

	"github.com/bcosta19/lab-carga/internal/database"
)

func TestSendListReadAndSubscribe(t *testing.T) {
	b, err := database.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err = b.DB.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,ativo,mantenedor,criado_em,atualizado_em) VALUES
		(1,'adm','Adm','x','admin',1,0,'2026','2026'), (2,'man','Man','x','dev',1,1,'2026','2026'),
		(3,'dev','Dev','x','dev',1,0,'2026','2026'), (4,'off','Off','x','admin',0,1,'2026','2026')`); err != nil {
		t.Fatal(err)
	}
	s := New(b.DB)
	changes, cancel := s.Subscribe(2)
	defer cancel()

	s.SendToRole("mantenedor", KindReport, "Novo relato", "/relatos")
	s.SendToRole("admin", KindAccessRequest, "Pedido", "/usuarios")
	s.Send([]int64{3, 3, 0}, KindRunDone, "Teste concluído", "/execucoes/x")

	select {
	case <-changes:
	case <-time.After(time.Second):
		t.Fatal("subscriber not signaled")
	}
	count := func(user int64) (int, int) {
		list, unread, err := s.List(user, 30)
		if err != nil {
			t.Fatal(err)
		}
		return len(list), unread
	}
	if n, u := count(2); n != 1 || u != 1 {
		t.Fatalf("maintainer: %d %d", n, u)
	}
	if n, _ := count(1); n != 1 {
		t.Fatalf("admin got %d (inactive users must be skipped)", n)
	}
	if n, _ := count(3); n != 1 {
		t.Fatalf("duplicate ids must notify once: %d", n)
	}
	if n, _ := count(4); n != 0 {
		t.Fatalf("inactive user notified: %d", n)
	}
	list, _, _ := s.List(2, 30)
	if err = s.MarkRead(3, list[0].ID); err != ErrNotFound {
		t.Fatalf("other user's notification: %v", err)
	}
	if err = s.MarkRead(2, 0); err != nil {
		t.Fatal(err)
	}
	if _, u := count(2); u != 0 {
		t.Fatalf("unread after mark all: %d", u)
	}
}
