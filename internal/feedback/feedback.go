// Package feedback stores reports (problems, improvement proposals, questions) sent from the
// panel and turns them into GitHub issues with labels and attached images.
package feedback

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bcosta19/lab-carga/internal/notify"
)

// Kind is the report type; Label is the GitHub label it becomes.
type Kind struct {
	ID    string `json:"id"`
	Name  string `json:"nome"`
	Label string `json:"label"`
}

// Tag is an area the user can mark; Label is the GitHub label it becomes.
type Tag struct {
	ID          string `json:"id"`
	Name        string `json:"nome"`
	Label       string `json:"label"`
	Color       string `json:"-"`
	Description string `json:"-"`
}

var Kinds = []Kind{
	{"problema", "Problema", "bug"},
	{"melhoria", "Proposta de melhoria", "enhancement"},
	{"duvida", "Dúvida", "question"},
}

var Tags = []Tag{
	{"painel", "Painel", "área: painel", "1d76db", "Telas e navegação do painel"},
	{"execucao", "Execução de testes", "área: execução", "0e8a16", "Fila, montagem do ambiente e k6"},
	{"relatorios", "Relatórios", "área: relatórios", "5319e7", "Relatórios, comparações e histórico"},
	{"ambiente", "Ambiente Docker", "área: ambiente", "fbca04", "Peças do ambiente: banco, PHP, Redis, workers"},
	{"projetos", "Projetos e repositórios", "área: projetos", "c5def5", "Repositórios Git, ZIPs e branches"},
	{"documentacao", "Documentação", "documentation", "0075ca", ""},
}

// SourceLabel marks every issue opened from the panel.
var SourceLabel = Tag{Label: "via painel", Color: "ededed", Description: "Relato enviado pelo painel do lab-carga"}

const (
	MaxAttachments     = 5
	MaxAttachmentBytes = 5 << 20
	maxTitle           = 120
	maxDescription     = 20000
	retryInterval      = 5 * time.Minute
)

var (
	ErrInvalid  = errors.New("dados inválidos")
	ErrNotFound = errors.New("relato não encontrado")
	imageExt    = map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}
)

type Report struct {
	ID          int64    `json:"id"`
	UserID      int64    `json:"usuario_id"`
	Author      string   `json:"autor"`
	Kind        string   `json:"tipo"`
	Title       string   `json:"titulo"`
	Description string   `json:"descricao"`
	Tags        []string `json:"etiquetas"`
	Attachments []string `json:"anexos"`
	IssueNumber int      `json:"issue_numero"`
	IssueURL    string   `json:"issue_url"`
	Error       string   `json:"erro"`
	CreatedAt   string   `json:"criado_em"`
	SentAt      string   `json:"enviado_em"`
}

// Attachment is an uploaded image before it is stored.
type Attachment struct {
	Data []byte
}

type Service struct {
	db  *sql.DB
	dir string  // dados/relatos/<id>/<file>
	env *GitHub // token from the environment (deploy secret); the panel connection wins
	// GitHub endpoints; replaced in tests.
	apiBase, oauthBase string
	wake               chan struct{}
	sendMu             sync.Mutex
	tokenMu            sync.Mutex // one refresh at a time: a used refresh token stops working
	connectMu          sync.Mutex
	connectAttempt     uint64
	pending            *pendingConnect
	labelsReady        atomic.Bool
	// Notify, when set, tells maintainers about new and failed reports and authors about their issues.
	Notify *notify.Service
	now    func() time.Time
}

// New creates the service; without a connection or env token, reports wait in the panel.
func New(db *sql.DB, dir string, env *GitHub) *Service {
	return &Service{db: db, dir: dir, env: env, apiBase: "https://api.github.com", oauthBase: "https://github.com", wake: make(chan struct{}, 1), now: time.Now}
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func findKind(id string) (Kind, bool) {
	i := slices.IndexFunc(Kinds, func(k Kind) bool { return k.ID == id })
	if i < 0 {
		return Kind{}, false
	}
	return Kinds[i], true
}

func findTag(id string) (Tag, bool) {
	i := slices.IndexFunc(Tags, func(t Tag) bool { return t.ID == id })
	if i < 0 {
		return Tag{}, false
	}
	return Tags[i], true
}

// Create validates and stores the report and its images, then wakes the sender.
func (s *Service) Create(userID int64, author, kind, title, description string, tags []string, files []Attachment) (Report, error) {
	title, description = strings.TrimSpace(title), strings.TrimSpace(description)
	if _, ok := findKind(kind); !ok || title == "" || description == "" || utf8.RuneCountInString(title) > maxTitle || len(description) > maxDescription || len(files) > MaxAttachments {
		return Report{}, ErrInvalid
	}
	clean := []string{}
	for _, t := range tags {
		if _, ok := findTag(t); !ok {
			return Report{}, ErrInvalid
		}
		if !slices.Contains(clean, t) {
			clean = append(clean, t)
		}
	}
	exts := make([]string, len(files))
	for i, f := range files {
		ext, ok := imageExt[http.DetectContentType(f.Data)]
		if !ok || len(f.Data) > MaxAttachmentBytes {
			return Report{}, fmt.Errorf("%w: anexe imagens PNG, JPEG, GIF ou WebP de até %d MB", ErrInvalid, MaxAttachmentBytes>>20)
		}
		exts[i] = ext
	}
	tagsJSON, _ := json.Marshal(clean)
	tx, err := s.db.Begin()
	if err != nil {
		return Report{}, err
	}
	defer tx.Rollback()
	now := formatTime(s.now())
	res, err := tx.Exec("INSERT INTO relatos(usuario_id,autor,tipo,titulo,descricao,etiquetas,criado_em) VALUES(?,?,?,?,?,?,?)", userID, author, kind, title, description, string(tagsJSON), now)
	if err != nil {
		return Report{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Report{}, err
	}
	dir := filepath.Join(s.dir, fmt.Sprint(id))
	names := []string{}
	if len(files) > 0 {
		if err = os.MkdirAll(dir, 0o700); err != nil {
			return Report{}, err
		}
	}
	for i, f := range files {
		name := fmt.Sprintf("imagem-%d%s", i+1, exts[i])
		if err = os.WriteFile(filepath.Join(dir, name), f.Data, 0o600); err != nil {
			os.RemoveAll(dir)
			return Report{}, err
		}
		names = append(names, name)
	}
	namesJSON, _ := json.Marshal(names)
	if _, err = tx.Exec("UPDATE relatos SET anexos=? WHERE id=?", string(namesJSON), id); err != nil {
		os.RemoveAll(dir)
		return Report{}, err
	}
	if err = tx.Commit(); err != nil {
		os.RemoveAll(dir)
		return Report{}, err
	}
	s.Wake()
	r, err := s.Get(id)
	if err == nil && s.Notify != nil {
		s.Notify.SendToRole("mantenedor", notify.KindReport, "Novo relato de "+author+": "+title, "/relatos")
	}
	return r, err
}

const reportColumns = "id,coalesce(usuario_id,0),autor,tipo,titulo,descricao,etiquetas,anexos,issue_numero,issue_url,erro,criado_em,coalesce(enviado_em,'')"

func scanReport(row interface{ Scan(...any) error }) (Report, error) {
	var r Report
	var tags, files string
	err := row.Scan(&r.ID, &r.UserID, &r.Author, &r.Kind, &r.Title, &r.Description, &tags, &files, &r.IssueNumber, &r.IssueURL, &r.Error, &r.CreatedAt, &r.SentAt)
	if errors.Is(err, sql.ErrNoRows) {
		return Report{}, ErrNotFound
	}
	if err != nil {
		return Report{}, err
	}
	if err = json.Unmarshal([]byte(tags), &r.Tags); err == nil {
		err = json.Unmarshal([]byte(files), &r.Attachments)
	}
	return r, err
}

func (s *Service) Get(id int64) (Report, error) {
	return scanReport(s.db.QueryRow("SELECT "+reportColumns+" FROM relatos WHERE id=?", id))
}

// List returns the user's reports, or everyone's when all is set (maintainers).
func (s *Service) List(userID int64, all bool) ([]Report, error) {
	rows, err := s.db.Query("SELECT "+reportColumns+" FROM relatos WHERE ? OR usuario_id=? ORDER BY id DESC LIMIT 200", all, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Report{}
	for rows.Next() {
		r, err := scanReport(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// AttachmentPath is the stored regular file for a valid attachment on this report.
func (s *Service) AttachmentPath(r Report, name string) string {
	stem, ok := strings.CutPrefix(strings.TrimSuffix(name, filepath.Ext(name)), "imagem-")
	n, _ := strconv.Atoi(stem)
	if r.ID <= 0 || !ok || n < 1 || n > MaxAttachments || stem != strconv.Itoa(n) || !slices.Contains(r.Attachments, name) {
		return ""
	}
	switch filepath.Ext(name) {
	case ".png", ".jpg", ".gif", ".webp":
	default:
		return ""
	}
	dir := filepath.Join(s.dir, strconv.FormatInt(r.ID, 10))
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return ""
	}
	path := filepath.Join(dir, name)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() > MaxAttachmentBytes {
		return ""
	}
	return path
}

// Wake asks the sender to try pending reports now.
func (s *Service) Wake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run sends pending reports to GitHub until ctx ends, retrying failures periodically.
// Each tick also renews the panel token before it expires, keeping the connection alive.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(retryInterval)
	defer t.Stop()
	for {
		if _, err := s.client(ctx); err != nil && !errors.Is(err, ErrNotConfigured) {
			log.Printf("relatos: GitHub: %v", err)
		}
		s.SendPending(ctx)
		s.watchIssues(ctx)
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-t.C:
		}
	}
}

func (s *Service) ensureLabels(ctx context.Context, gh *GitHub) error {
	if s.labelsReady.Load() {
		return nil
	}
	for _, t := range append(slices.Clone(Tags), SourceLabel) {
		if t.Color == "" {
			continue // GitHub default labels (documentation)
		}
		if err := gh.EnsureLabel(ctx, t.Label, t.Color, t.Description); err != nil {
			return err
		}
	}
	s.labelsReady.Store(true)
	return nil
}

// SendPending opens issues for reports not yet sent; errors are kept on the report.
func (s *Service) SendPending(ctx context.Context) {
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	rows, err := s.db.Query("SELECT id FROM relatos WHERE enviado_em IS NULL ORDER BY id")
	if err != nil {
		log.Printf("relatos: %v", err)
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
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		gh, err := s.client(ctx)
		if errors.Is(err, ErrNotConfigured) {
			return // kept as "Aguardando envio" until someone connects GitHub
		}
		if err == nil {
			err = s.ensureLabels(ctx, gh)
		}
		var r Report
		if err == nil {
			r, err = s.Get(id)
		}
		if err == nil {
			err = s.send(ctx, gh, r)
		}
		if err != nil {
			log.Printf("relatos: relato %d: %v", id, err)
			// Maintainers hear about the first failure only, not every retry.
			if res, dbErr := s.db.Exec("UPDATE relatos SET erro=? WHERE id=? AND erro=''", err.Error(), id); dbErr == nil && s.Notify != nil {
				if n, _ := res.RowsAffected(); n == 1 {
					s.Notify.SendToRole("mantenedor", notify.KindReportFailed, fmt.Sprintf("Relato #%d não virou issue: %v", id, err), "/relatos")
				}
			}
			s.db.Exec("UPDATE relatos SET erro=? WHERE id=?", err.Error(), id)
		}
	}
}

// attachmentRepoPath includes a digest of the content: report IDs restart when the laboratory is
// reset or migrated, and GitHub keeps the old file when the same path is uploaded again.
func attachmentRepoPath(id int64, name string, data []byte) string {
	digest := sha256.Sum256(data)
	return fmt.Sprintf("relatos/%d-%x/%s", id, digest[:6], name)
}

func (s *Service) send(ctx context.Context, gh *GitHub, r Report) error {
	urls := make([]string, len(r.Attachments))
	for i, name := range r.Attachments {
		path := s.AttachmentPath(r, name)
		if path == "" {
			return fmt.Errorf("%w: anexo inválido ou ausente", ErrInvalid)
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		data, err := io.ReadAll(io.LimitReader(f, MaxAttachmentBytes+1))
		f.Close()
		if err != nil {
			return err
		}
		if len(data) > MaxAttachmentBytes || imageExt[http.DetectContentType(data)] != filepath.Ext(name) {
			return fmt.Errorf("%w: conteúdo do anexo não corresponde à imagem esperada", ErrInvalid)
		}
		if urls[i], err = gh.UploadAttachment(ctx, attachmentRepoPath(r.ID, name, data), data); err != nil {
			return err
		}
	}
	number, url, err := gh.CreateIssue(ctx, r.Title, IssueBody(r, urls), IssueLabels(r))
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE relatos SET issue_numero=?, issue_url=?, erro='', enviado_em=? WHERE id=?", number, url, formatTime(s.now()), r.ID)
	return err
}

// IssueLabels maps the type and areas to GitHub labels.
func IssueLabels(r Report) []string {
	k, _ := findKind(r.Kind)
	labels := []string{k.Label, SourceLabel.Label}
	for _, id := range r.Tags {
		if t, ok := findTag(id); ok {
			labels = append(labels, t.Label)
		}
	}
	return labels
}

// IssueBody follows the sections of .github/ISSUE_TEMPLATE, so issues look the same
// whether opened on GitHub or from the panel.
func IssueBody(r Report, attachmentURLs []string) string {
	k, _ := findKind(r.Kind)
	var b strings.Builder
	fmt.Fprintf(&b, "### Tipo\n\n%s\n\n### Descrição\n\n%s\n\n### Áreas\n\n", k.Name, r.Description)
	if len(r.Tags) == 0 {
		b.WriteString("_Nenhuma área informada._\n")
	}
	for _, id := range r.Tags {
		if t, ok := findTag(id); ok {
			fmt.Fprintf(&b, "- %s\n", t.Name)
		}
	}
	b.WriteString("\n### Anexos\n\n")
	if len(attachmentURLs) == 0 {
		b.WriteString("_Sem anexos._\n")
	}
	for i, u := range attachmentURLs {
		fmt.Fprintf(&b, "![%s](%s)\n", r.Attachments[i], u)
	}
	fmt.Fprintf(&b, "\n---\n_Enviado por %s pelo painel do lab-carga em %s (relato #%d)._\n", r.Author, r.CreatedAt, r.ID)
	return b.String()
}

// Retry clears the last error and wakes the sender.
func (s *Service) Retry(id int64) error {
	res, err := s.db.Exec("UPDATE relatos SET erro='' WHERE id=? AND enviado_em IS NULL", id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.Wake()
	return nil
}

// watchIssues tells authors when the issue of their report is closed or gets a new comment.
// One request per tick: issues with the panel label, most recently updated first.
func (s *Service) watchIssues(ctx context.Context) {
	if s.Notify == nil {
		return
	}
	type tracked struct {
		id, userID int64
		title      string
		comments   int
	}
	rows, err := s.db.Query("SELECT id,coalesce(usuario_id,0),titulo,issue_numero,issue_comentarios FROM relatos WHERE issue_numero>0 AND issue_estado='open'")
	if err != nil {
		return
	}
	open := map[int]tracked{}
	for rows.Next() {
		var t tracked
		var number int
		if rows.Scan(&t.id, &t.userID, &t.title, &number, &t.comments) == nil {
			open[number] = t
		}
	}
	rows.Close()
	if len(open) == 0 {
		return
	}
	gh, err := s.client(ctx)
	if err != nil {
		return
	}
	var issues []struct {
		Number   int    `json:"number"`
		State    string `json:"state"`
		Comments int    `json:"comments"`
		HTMLURL  string `json:"html_url"`
	}
	if err = gh.do(ctx, http.MethodGet, "/issues?labels="+url.QueryEscape(SourceLabel.Label)+"&state=all&sort=updated&per_page=100", nil, &issues); err != nil {
		log.Printf("relatos: acompanhar issues: %v", err)
		return
	}
	for _, is := range issues {
		t, ok := open[is.Number]
		if !ok {
			continue
		}
		if is.Comments > t.comments {
			s.db.Exec("UPDATE relatos SET issue_comentarios=? WHERE id=?", is.Comments, t.id)
			s.Notify.Send([]int64{t.userID}, notify.KindIssueComment, fmt.Sprintf("Novo comentário na issue #%d: %s", is.Number, t.title), is.HTMLURL)
		}
		if is.State == "closed" {
			s.db.Exec("UPDATE relatos SET issue_estado='closed' WHERE id=?", t.id)
			s.Notify.Send([]int64{t.userID}, notify.KindIssueClosed, fmt.Sprintf("Issue #%d fechada: %s", is.Number, t.title), is.HTMLURL)
		}
	}
}
