// Package notify stores per-user panel notifications and pushes them live to open pages.
package notify

import (
	"database/sql"
	"errors"
	"log"
	"sync"
	"time"
)

type Notification struct {
	ID        int64  `json:"id"`
	Kind      string `json:"tipo"`
	Title     string `json:"titulo"`
	Link      string `json:"link"`
	CreatedAt string `json:"criada_em"`
	ReadAt    string `json:"lida_em"`
}

// Kinds shown in the panel.
const (
	KindAccessRequest = "pedido_acesso"
	KindReport        = "relato"
	KindReportFailed  = "relato_falhou"
	KindIssueClosed   = "issue_fechada"
	KindIssueComment  = "issue_comentario"
	KindRunDone       = "teste_concluido"
	KindRunFailed     = "teste_falhou"
	KindRunCanceled   = "teste_cancelado"
	KindUpdate        = "atualizacao"
	KindUpdateFailed  = "atualizacao_falhou"
)

var ErrNotFound = errors.New("notificação não encontrada")

type Service struct {
	db   *sql.DB
	mu   sync.Mutex
	subs map[int64]map[chan struct{}]struct{}
	now  func() time.Time
}

func New(db *sql.DB) *Service {
	return &Service{db: db, subs: map[int64]map[chan struct{}]struct{}{}, now: time.Now}
}

// Send notifies each user once; failures are logged, never block the caller's action.
func (s *Service) Send(userIDs []int64, kind, title, link string) {
	now := s.now().UTC().Format(time.RFC3339)
	seen := map[int64]bool{}
	for _, id := range userIDs {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		if _, err := s.db.Exec("INSERT INTO notificacoes(usuario_id,tipo,titulo,link,criada_em) VALUES(?,?,?,?,?)", id, kind, title, link, now); err != nil {
			log.Printf("notificações: %v", err)
			continue
		}
		s.signal(id)
	}
}

// SendToRole notifies active admins ("admin") or maintainers ("mantenedor").
func (s *Service) SendToRole(role, kind, title, link string) {
	query := "SELECT id FROM usuarios WHERE ativo=1 AND papel='admin'"
	if role == "mantenedor" {
		query = "SELECT id FROM usuarios WHERE ativo=1 AND mantenedor=1"
	}
	rows, err := s.db.Query(query)
	if err != nil {
		log.Printf("notificações: %v", err)
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	s.Send(ids, kind, title, link)
}

// List returns the latest notifications and the unread count.
func (s *Service) List(userID int64, limit int) ([]Notification, int, error) {
	rows, err := s.db.Query("SELECT id,tipo,titulo,link,criada_em,coalesce(lida_em,'') FROM notificacoes WHERE usuario_id=? ORDER BY id DESC LIMIT ?", userID, limit)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	list := []Notification{}
	for rows.Next() {
		var n Notification
		if err := rows.Scan(&n.ID, &n.Kind, &n.Title, &n.Link, &n.CreatedAt, &n.ReadAt); err != nil {
			return nil, 0, err
		}
		list = append(list, n)
	}
	if err = rows.Err(); err != nil {
		return nil, 0, err
	}
	var unread int
	err = s.db.QueryRow("SELECT count(*) FROM notificacoes WHERE usuario_id=? AND lida_em IS NULL", userID).Scan(&unread)
	return list, unread, err
}

// MarkRead marks one notification (id > 0) or all of them as read.
func (s *Service) MarkRead(userID, id int64) error {
	now := s.now().UTC().Format(time.RFC3339)
	res, err := s.db.Exec("UPDATE notificacoes SET lida_em=? WHERE usuario_id=? AND lida_em IS NULL AND (?=0 OR id=?)", now, userID, id, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 && id > 0 {
		var exists int
		s.db.QueryRow("SELECT count(*) FROM notificacoes WHERE usuario_id=? AND id=?", userID, id).Scan(&exists)
		if exists == 0 {
			return ErrNotFound
		}
	}
	s.signal(userID)
	return nil
}

// Subscribe returns a channel that ticks when the user's notifications change.
func (s *Service) Subscribe(userID int64) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.mu.Lock()
	if s.subs[userID] == nil {
		s.subs[userID] = map[chan struct{}]struct{}{}
	}
	s.subs[userID][ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs[userID], ch)
		s.mu.Unlock()
	}
}

func (s *Service) signal(userID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.subs[userID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}
