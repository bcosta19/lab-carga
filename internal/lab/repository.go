package lab

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Project is an application tracked via git repository: the lab keeps a
// clone in dados/projetos/<id>/repo, fetches updates on its own (or via webhook) and
// turns each new commit into an upload ready to test, as if the developer uploaded a zip.
type Project struct {
	ID            string            `json:"id"`
	Name          string            `json:"nome"`
	Repo          string            `json:"repo"`
	DefaultBranch string            `json:"branch_padrao"`
	TrackBranches []string          `json:"acompanhar"`
	BranchCommits map[string]string `json:"commits_branches,omitempty"`
	DB            string            `json:"banco"`
	Requester     string            `json:"solicitante"`
	CreatedAt     time.Time         `json:"criado_em"`
	// Minutes between checks for new commits (0: only via button or webhook).
	Interval int `json:"intervalo_min"`
	// Enqueues a test with the project's setup on each new commit.
	RunOnUpdate bool   `json:"rodar_ao_atualizar"`
	Secret      string `json:"segredo"` // webhook token
	// Creator and members (the creator included). Projects without an owner predate
	// ownership and stay shared: any logged-in user manages them.
	OwnerID int64   `json:"dono_id,omitempty"`
	Members []int64 `json:"membros,omitempty"`
	// The first fetch of the default branch takes the database from .env.example (DB_CONNECTION).
	DetectDB bool `json:"detectar_banco,omitempty"`
	// Parts and parameters saved in the dashboard; without them, detection and montagem.json apply.
	Setup *Params `json:"montagem,omitempty"`

	Commit    string     `json:"commit,omitempty"`
	Message   string     `json:"mensagem,omitempty"`
	Upload    string     `json:"envio,omitempty"` // upload for the current commit
	CheckedAt *time.Time `json:"verificado_em,omitempty"`
	UpdatedAt *time.Time `json:"atualizado_em,omitempty"`
	Error     string     `json:"erro,omitempty"`
}

// UnmarshalJSON accepts projects prior to branch separation.
func (p *Project) UnmarshalJSON(b []byte) error {
	type project Project
	var v struct {
		*project
		LegacyBranch string `json:"branch"`
	}
	v.project = (*project)(p)
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if p.DefaultBranch == "" {
		p.DefaultBranch = v.LegacyBranch
	}
	if p.TrackBranches == nil && p.DefaultBranch != "" {
		p.TrackBranches = []string{p.DefaultBranch}
	}
	return nil
}

// Shared reports a project created before ownership: anyone logged in manages it.
func (p *Project) Shared() bool { return p.OwnerID == 0 }

func (p *Project) IsMember(user int64) bool { return user != 0 && slices.Contains(p.Members, user) }

// DuplicateRepoError reports that the repository already belongs to another project.
type DuplicateRepoError struct {
	ID   string
	Name string
}

func (e *DuplicateRepoError) Error() string {
	return fmt.Sprintf("este repositório já está no laboratório, no projeto %q", e.Name)
}

// ErrOwnerMember: the owner always stays among the members.
var ErrOwnerMember = errors.New("o dono não pode sair do projeto")

// RepoKey normalizes a repository address so the HTTPS and SSH forms of the same
// repository match: host in lowercase, without scheme, user or port, scp-like ":" as
// "/", without the .git suffix and trailing slashes. Local paths keep only the path.
func RepoKey(repo string) string {
	repo = strings.TrimSpace(repo)
	var host, rest string
	if scheme, after, ok := strings.Cut(repo, "://"); ok {
		if strings.EqualFold(scheme, "file") {
			return "file:" + trimRepoPath(after)
		}
		host, rest, _ = strings.Cut(after, "/")
		if i := strings.LastIndex(host, "@"); i >= 0 {
			host = host[i+1:]
		}
		if h, port, ok := strings.Cut(host, ":"); ok && !strings.Contains(port, ":") {
			host = h
		}
	} else if strings.HasPrefix(repo, "/") {
		return "file:" + trimRepoPath(repo)
	} else if h, after, ok := strings.Cut(repo, ":"); ok && !strings.Contains(h, "/") {
		host, rest = h, after
		if i := strings.LastIndex(host, "@"); i >= 0 {
			host = host[i+1:]
		}
	} else {
		return trimRepoPath(repo)
	}
	return strings.ToLower(host) + "/" + trimRepoPath(rest)
}

func trimRepoPath(p string) string {
	p = strings.Trim(p, "/")
	p = strings.TrimSuffix(p, ".git")
	return strings.Trim(p, "/")
}

// RepoName suggests the project name: the last path segment, without .git.
func RepoName(repo string) string {
	key := RepoKey(repo)
	if i := strings.LastIndexAny(key, "/:"); i >= 0 {
		key = key[i+1:]
	}
	return key
}

// FindProjectByRepo returns the project tracking the repository (by RepoKey), skipping exceptID.
func (l *Lab) FindProjectByRepo(repo, exceptID string) *Project {
	key := RepoKey(repo)
	for _, p := range l.ListProjects() {
		if p.ID != exceptID && RepoKey(p.Repo) == key {
			return p
		}
	}
	return nil
}

func (l *Lab) checkUniqueRepo(p *Project) error {
	if other := l.FindProjectByRepo(p.Repo, p.ID); other != nil {
		return &DuplicateRepoError{ID: other.ID, Name: other.Name}
	}
	return nil
}

// RemoteDefaultBranch reads the remote HEAD (git ls-remote --symref); without it, "main".
func RemoteDefaultBranch(ctx context.Context, repo string) (string, error) {
	remote, err := approvedRepo(repo, true)
	if err != nil {
		return "", err
	}
	return defaultBranch(ctx, repo, remote.protocol)
}

func defaultBranch(ctx context.Context, repo, protocol string) (string, error) {
	out, err := runGit(ctx, "", protocol, "ls-remote", "--symref", "--", repo, "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			if name, _, ok := strings.Cut(ref, "\t"); ok && safeBranch(name) {
				return name, nil
			}
		}
	}
	return "main", nil
}

// RepoFromLink reduces a link copied from the browser to the repository address:
// GitLab pages after "/-/" (tree, blob, merge_requests...) and GitHub pages after
// dono/repositório are dropped, along with query and fragment. Other forms pass through.
func RepoFromLink(repo string) string {
	repo = strings.TrimSpace(repo)
	u, err := url.Parse(repo)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return repo
	}
	// Works on the escaped path so an encoded "/" or "-" never counts as a page boundary.
	p, _, _ := strings.Cut(u.EscapedPath(), "/-/")
	if strings.EqualFold(u.Hostname(), "github.com") {
		if parts := strings.SplitN(strings.Trim(p, "/"), "/", 3); len(parts) == 3 {
			p = "/" + parts[0] + "/" + parts[1]
		}
	}
	unescaped, err := url.PathUnescape(p)
	if err != nil {
		return repo
	}
	u.Path, u.RawPath, u.RawQuery, u.Fragment, u.ForceQuery = unescaped, p, "", "", false
	return u.String()
}

// NormalizeNetworkRepo accepts browser links at the HTTP boundary. URL credentials
// are never stripped into an accepted address; RepoFromLink preserves userinfo.
func NormalizeNetworkRepo(raw string) (string, error) {
	repo := RepoFromLink(raw)
	if err := ValidateNetworkRepo(repo); err != nil {
		return "", err
	}
	return repo, nil
}

// sshAddress is the scp-like SSH address (git@host:path.git) of an http(s) link; "" for other
// forms and IPv6 hosts. It assumes the provider's SSH runs on the same host with user "git".
func sshAddress(repo string) string {
	u, err := url.Parse(repo)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || strings.Contains(u.Hostname(), ":") {
		return ""
	}
	p := trimRepoPath(u.Path)
	if p == "" {
		return ""
	}
	return "git@" + u.Hostname() + ":" + p + ".git"
}

// ResolveRepo returns the address the lab uses for the repository and its default branch.
// Developers paste the HTTPS link, which private repositories refuse without credentials;
// then the SSH address of the same repository is tried with the server key and kept if it answers.
func ResolveRepo(ctx context.Context, repo string) (resolved, branch string, err error) {
	return resolveRepo(ctx, repo, true)
}

// ResolveNetworkRepo resolves an approved network address without allowing local paths.
func ResolveNetworkRepo(ctx context.Context, repo string) (resolved, branch string, err error) {
	return resolveRepo(ctx, repo, false)
}

func resolveRepo(ctx context.Context, repo string, allowLocal bool) (resolved, branch string, err error) {
	remote, err := approvedRepo(repo, allowLocal)
	if err != nil {
		return "", "", err
	}
	// HTTPS gets part of the deadline so a slow answer still leaves time for SSH.
	httpsCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	branch, err = defaultBranch(httpsCtx, repo, remote.protocol)
	cancel()
	if err == nil {
		return repo, branch, nil
	}
	ssh := sshAddress(repo)
	if ssh == "" || ctx.Err() != nil {
		return "", "", err
	}
	sshRemote, sshErr := approvedRepo(ssh, false)
	if sshErr == nil {
		branch, sshErr = defaultBranch(ctx, ssh, sshRemote.protocol)
	}
	if sshErr != nil {
		return "", "", fmt.Errorf("%w; por SSH: %v", err, sshErr)
	}
	return ssh, branch, nil
}

var (
	errInvalidRepo = errors.New("endereço do repositório inválido (ex.: https://github.com/equipe/app ou git@github.com:equipe/app.git)")
	errLocalRepo   = errors.New("informe um repositório de rede; caminhos locais e file:// não são aceitos pela API")

	repoHost    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]*$`)
	sshUser     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
	scpRepo     = regexp.MustCompile(`^([A-Za-z0-9_][A-Za-z0-9._-]*)@([A-Za-z0-9][A-Za-z0-9.-]*|\[[0-9A-Fa-f:.]+\]):[^:].*$`)
	validBranch = regexp.MustCompile(`^[A-Za-z0-9._/][A-Za-z0-9._/-]{0,99}$`)
	projectID   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)
)

func (l *Lab) projectDir(id string) string { return filepath.Join(l.dataDir, "projetos", id) }

func (l *Lab) LoadProject(id string) (*Project, error) {
	if !projectID.MatchString(id) {
		return nil, os.ErrNotExist
	}
	b, err := l.DB.LoadProject(id)
	if err != nil {
		return nil, err
	}
	var p Project
	return &p, json.Unmarshal(b, &p)
}

func (l *Lab) saveProject(p *Project) error {
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return l.DB.SaveProject(b)
}

// UpdateProject reads, modifies and writes under lock, shared by sync and the dashboard.
func (l *Lab) UpdateProject(id string, f func(*Project) error) (*Project, error) {
	l.projectsMu.Lock()
	defer l.projectsMu.Unlock()
	p, err := l.LoadProject(id)
	if err != nil {
		return nil, err
	}
	repo := p.Repo
	if err := f(p); err != nil {
		return nil, err
	}
	if p.Repo != repo {
		if _, err := approvedRepo(p.Repo, true); err != nil {
			return nil, err
		}
		if RepoKey(p.Repo) != RepoKey(repo) {
			if err := l.checkUniqueRepo(p); err != nil {
				return nil, err
			}
		}
	}
	return p, l.saveProject(p)
}

// AddMember includes the user among the project members (no effect if already there).
func (l *Lab) AddMember(id string, user int64) (*Project, error) {
	return l.UpdateProject(id, func(p *Project) error {
		if !p.IsMember(user) {
			p.Members = append(p.Members, user)
		}
		return nil
	})
}

// RemoveMember takes the user out of the members; the owner cannot leave.
func (l *Lab) RemoveMember(id string, user int64) (*Project, error) {
	return l.UpdateProject(id, func(p *Project) error {
		if user == p.OwnerID && !p.Shared() {
			return ErrOwnerMember
		}
		p.Members = slices.DeleteFunc(p.Members, func(m int64) bool { return m == user })
		return nil
	})
}

func (l *Lab) ListProjects() []*Project {
	data, _ := l.DB.ListProjects()
	var list []*Project
	for _, b := range data {
		var p Project
		if json.Unmarshal(b, &p) == nil {
			list = append(list, &p)
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

func ValidateProject(p *Project) error {
	if err := ValidateRepo(p.Repo); err != nil {
		return err
	}
	switch {
	case p.Name == "" || len(p.Name) > 80:
		return errors.New("informe o nome do projeto")
	case !safeBranch(p.DefaultBranch):
		return errors.New("branch inválida")
	case EngineNames[p.DB] == "":
		return errors.New("escolha o banco de dados que a aplicação usa")
	case p.Interval < 0 || p.Interval > 7*24*60:
		return errors.New("intervalo de busca inválido")
	}
	for _, branch := range p.TrackBranches {
		if !safeBranch(branch) {
			return errors.New("branch acompanhada inválida")
		}
	}
	return nil
}

// ValidateRepo validates repository syntax, including local paths for trusted
// callers. Network operations also enforce the destination policy below.
func ValidateRepo(repo string) error {
	_, err := parseRepo(repo)
	return err
}

// ValidateNetworkRepo accepts only normalized addresses using an approved host
// and port. It is not an egress control: resolution and network policy are external.
func ValidateNetworkRepo(repo string) error {
	_, err := approvedRepo(repo, false)
	return err
}

type remoteRepo struct {
	protocol string
	host     string
	port     string
}

func approvedRepo(repo string, allowLocal bool) (remoteRepo, error) {
	remote, err := parseRepo(repo)
	if err != nil {
		return remoteRepo{}, err
	}
	if remote.protocol == "file" && !allowLocal {
		return remoteRepo{}, errLocalRepo
	}
	return remote, nil
}

func parseRepo(repo string) (remoteRepo, error) {
	if len(repo) < 2 || len(repo) > 512 || strings.IndexFunc(repo, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) >= 0 {
		return remoteRepo{}, errInvalidRepo
	}
	if filepath.IsAbs(repo) {
		return remoteRepo{protocol: "file"}, nil
	}
	scheme, _, explicit := strings.Cut(repo, "://")
	if !explicit {
		if m := scpRepo.FindStringSubmatch(repo); m != nil {
			host := strings.Trim(m[2], "[]")
			if validRepoHost(host) {
				return remoteRepo{protocol: "ssh", host: host}, nil
			}
		}
		return remoteRepo{}, errInvalidRepo
	}
	switch scheme {
	case "file", "http", "https", "ssh", "git":
	default:
		return remoteRepo{}, errInvalidRepo
	}
	u, err := url.Parse(repo)
	if err != nil {
		return remoteRepo{}, errInvalidRepo
	}
	// HTTP(S) may carry a read token (https://oauth2:<token>@host/...); the panel
	// shows the address through SanitizeRepo. SSH users never carry a password.
	if u.User != nil && scheme != "http" && scheme != "https" {
		if _, hasPassword := u.User.Password(); hasPassword || !sshUser.MatchString(u.User.Username()) {
			return remoteRepo{}, errInvalidRepo
		}
	}
	if u.Path == "" || u.Path == "/" || u.RawQuery != "" || u.ForceQuery ||
		strings.Contains(repo, "#") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return remoteRepo{}, errInvalidRepo
	}
	if scheme == "file" {
		if (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) || !filepath.IsAbs(u.Path) {
			return remoteRepo{}, errInvalidRepo
		}
		return remoteRepo{protocol: "file"}, nil
	}
	host, port := u.Hostname(), u.Port()
	if !validRepoHost(host) || strings.HasSuffix(u.Host, ":") {
		return remoteRepo{}, errInvalidRepo
	}
	if port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || port[0] == '0' {
			return remoteRepo{}, errInvalidRepo
		}
	}
	return remoteRepo{protocol: scheme, host: host, port: port}, nil
}

func validRepoHost(host string) bool {
	if strings.Contains(host, ":") {
		return net.ParseIP(host) != nil
	}
	return repoHost.MatchString(host)
}

// SanitizeRepo removes URL credentials and browser metadata from a stored address
// for display. It must not be used to turn an invalid address into an accepted one.
func SanitizeRepo(repo string) string {
	if !filepath.IsAbs(repo) && strings.Contains(repo, "://") {
		if u, err := url.Parse(repo); err == nil {
			if u.User != nil {
				if _, password := u.User.Password(); u.Scheme != "ssh" || password {
					u.User = nil
				}
			}
			u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = "", "", "", false
			repo = u.String()
		}
	}
	if ValidateRepo(repo) != nil {
		return "[endereço omitido]"
	}
	return repo
}

var urlCredentials = regexp.MustCompile(`://[^/@\s'"]+@`)

// SanitizeRepoError hides URL credentials that Git echoes in its diagnostics.
func SanitizeRepoError(message string) string {
	return urlCredentials.ReplaceAllString(message, "://***@")
}

func safeBranch(ref string) bool {
	return validBranch.MatchString(ref) && !strings.Contains(ref, "..") &&
		!strings.Contains(ref, "//") && !strings.HasSuffix(ref, "/") &&
		!strings.HasSuffix(ref, ".") && !strings.HasSuffix(ref, ".lock")
}

func (l *Lab) NewProject(p *Project) error {
	if err := ValidateProject(p); err != nil {
		return err
	}
	if _, err := approvedRepo(p.Repo, true); err != nil {
		return err
	}
	if p.TrackBranches == nil {
		p.TrackBranches = []string{p.DefaultBranch}
	}
	if p.OwnerID != 0 && !p.IsMember(p.OwnerID) {
		p.Members = append([]int64{p.OwnerID}, p.Members...)
	}
	secret := make([]byte, 16)
	rand.Read(secret)
	p.Secret, p.CreatedAt = hex.EncodeToString(secret), time.Now()
	l.projectsMu.Lock()
	defer l.projectsMu.Unlock()
	if err := l.checkUniqueRepo(p); err != nil {
		return err
	}
	base := slugify(p.Name)
	p.ID = base
	for i := 2; ; i++ {
		err := os.MkdirAll(filepath.Join(l.dataDir, "projetos"), 0o755)
		if err == nil {
			err = os.Mkdir(l.projectDir(p.ID), 0o755)
		}
		if err == nil {
			break
		} else if !os.IsExist(err) {
			return err
		}
		p.ID = fmt.Sprintf("%s-%d", base, i)
	}
	return l.saveProject(p)
}

// SaveSetup stores the parts and parameters of a test as the project's default.
func (l *Lab) SaveSetup(id string, par Params) error {
	_, err := l.UpdateProject(id, func(p *Project) error {
		p.Setup = &par
		return nil
	})
	return err
}

type syncRequest struct {
	id     string
	force  bool // redoes the upload of a commit that failed
	branch string
}

// RequestSync schedules an immediate fetch (dashboard button, webhook or new project).
func (l *Lab) RequestSync(id string, force bool) {
	select {
	case l.syncRequests <- syncRequest{id: id, force: force}:
	default: // queue full: periodic check will handle it
	}
}

// RequestBranchSync schedules only one tracked branch.
func (l *Lab) RequestBranchSync(id, branch string) {
	select {
	case l.syncRequests <- syncRequest{id: id, branch: branch}:
	default:
	}
}

func (l *Lab) SyncingNow() string {
	l.projectsMu.Lock()
	defer l.projectsMu.Unlock()
	return l.syncing
}

// StartSync fetches new commits for each project at the configured interval
// and serves immediate requests. One sync at a time.
func (l *Lab) StartSync(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		checkDue := func() {
			for _, p := range l.ListProjects() {
				if p.Interval > 0 && (p.CheckedAt == nil || time.Since(*p.CheckedAt) >= time.Duration(p.Interval)*time.Minute) {
					l.syncLogging(ctx, p.ID, false)
				}
			}
		}
		checkDue()
		for {
			select {
			case <-ctx.Done():
				return
			case req := <-l.syncRequests:
				if err := l.syncBranch(ctx, req.id, req.force, req.branch); err != nil && ctx.Err() == nil {
					log.Printf("projeto %s: %v", req.id, err)
				}
			case <-ticker.C:
				checkDue()
			}
		}
	}()
	return done
}

func (l *Lab) syncLogging(ctx context.Context, id string, force bool) {
	if err := l.sync(ctx, id, force); err != nil && ctx.Err() == nil {
		log.Printf("projeto %s: %v", id, err)
	}
}

// sync updates the project clone and, if the commit changed, generates its upload
// (and enqueues the automatic test, if enabled).
func (l *Lab) sync(ctx context.Context, id string, force bool) error {
	return l.syncBranch(ctx, id, force, "")
}

// PauseSync waits for a running repository update and prevents another from
// starting until released. API writers must be excluded by the caller too.
func (l *Lab) PauseSync() func() {
	l.syncMu.Lock()
	return l.syncMu.Unlock
}

func (l *Lab) syncBranch(ctx context.Context, id string, force bool, selected string) error {
	l.syncMu.RLock()
	defer l.syncMu.RUnlock()
	p, err := l.LoadProject(id)
	if err != nil {
		return err
	}
	l.projectsMu.Lock()
	l.syncing = id
	l.projectsMu.Unlock()
	defer func() {
		l.projectsMu.Lock()
		l.syncing = ""
		l.projectsMu.Unlock()
	}()

	record := func(f func(*Project)) {
		now := time.Now()
		l.UpdateProject(id, func(p *Project) error {
			p.CheckedAt = &now
			f(p)
			return nil
		})
	}
	var firstErr error
	for _, branch := range p.TrackBranches {
		if selected != "" && selected != branch {
			continue
		}
		v, err := l.CheckRef(ctx, id, branch)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if branch == p.DefaultBranch && p.DetectDB {
			db := l.exampleDB(ctx, id, v.Commit)
			if updated, err := l.UpdateProject(id, func(cur *Project) error {
				if cur.DetectDB && db != "" {
					cur.DB = db
				}
				cur.DetectDB = false
				return nil
			}); err == nil {
				p = updated
			}
		}
		prev := p.BranchCommits[branch]
		if prev == "" && branch == p.DefaultBranch {
			prev = p.Commit
		}
		if prev == v.Commit && !force {
			continue
		}
		var upload *Upload
		if v.Ready {
			upload, err = l.CreateRefUpload(ctx, id, branch, p.Requester)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue
			}
			v.Commit, v.Message = upload.Commit, upload.Message
		}
		// With automatic tests on, the default branch is also tested on its first commit: the dev pastes the
		// link and gets a report without another step. Other branches only test what comes after.
		if upload != nil && p.RunOnUpdate && prev != v.Commit && (prev != "" || branch == p.DefaultBranch) {
			if err := l.autoTest(p, upload); err != nil {
				if firstErr == nil {
					firstErr = err
				}
				continue // commit not recorded: the next fetch tries the test again
			}
		}
		now := time.Now()
		record(func(cur *Project) {
			if cur.BranchCommits == nil {
				cur.BranchCommits = make(map[string]string)
			}
			cur.BranchCommits[branch] = v.Commit
			if branch == cur.DefaultBranch {
				cur.Commit, cur.Message, cur.UpdatedAt, cur.Upload = v.Commit, v.Message, &now, ""
				if upload != nil {
					cur.Upload = upload.ID
				}
			}
		})
	}
	record(func(p *Project) {
		p.Error = ""
		if firstErr != nil {
			p.Error = firstErr.Error()
		}
	})
	return firstErr
}

func (l *Lab) autoTest(p *Project, upload *Upload) error {
	par := DefaultParams(upload)
	if p.Setup != nil {
		par = AdjustToUpload(*p.Setup, upload)
	}
	e, err := l.NewRun(upload, par, "automático (commit "+upload.Commit[:7]+")", 0)
	if err != nil {
		return fmt.Errorf("teste automático não criado: %w", err)
	}
	l.Enqueue(e.ID)
	log.Printf("projeto %s: teste automático %s na fila", p.ID, e.ID)
	return nil
}

// AdjustToUpload adapts saved parameters (from another commit) to the upload: scenarios and
// seeders that disappeared are removed, compose services that changed revert to detected ones.
func AdjustToUpload(par Params, u *Upload) Params {
	d := u.Detection
	par.Scenarios = filterSlice(par.Scenarios, func(c string) bool { return contains(d.Scenarios, c) })
	if len(par.Scenarios) == 0 {
		par.Scenarios = d.Scenarios
	}
	if par.Seeder != "" && !contains(d.Seeders, par.Seeder) {
		par.Seeder = ""
		if len(d.Seeders) > 0 {
			par.Seeder = d.Seeders[0]
		}
	}
	if par.Environment == EnvCompose {
		if c := d.Compose; c == nil || c.Error != "" {
			par.Environment = EnvDefault
		} else {
			if c.Service(par.ComposeEntry) == nil {
				par.ComposeEntry, par.AppPort = c.Entry, c.EntryPort
			}
			if c.Service(par.ComposeArtisan) == nil {
				par.ComposeArtisan = c.Artisan
			}
		}
	}
	if par.Environment == EnvDockerfile && !d.Dockerfile {
		par.Environment = EnvDefault
	}
	if par.Variables == nil {
		par.Variables = map[string]string{}
	}
	return par
}

func filterSlice(l []string, keep func(string) bool) []string {
	var r []string
	for _, x := range l {
		if keep(x) {
			r = append(r, x)
		}
	}
	return r
}

// git runs local commands with no Git transport enabled, including lazy fetches.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	return runGit(ctx, dir, "", args...)
}

func gitRemote(ctx context.Context, dir, repo string, args ...string) (string, error) {
	remote, err := approvedRepo(repo, true)
	if err != nil {
		return "", err
	}
	return runGit(ctx, dir, remote.protocol, args...)
}

// runGit never prompts for a password (the service has no terminal). Local
// commands (protocol "") get no transport, so they cannot fetch lazily.
func runGit(ctx context.Context, dir, protocol string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=/bin/true",
		"GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=accept-new")
	if protocol == "" {
		cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=")
	}
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("git %s: %w", args[0], ctx.Err())
		}
		if exit, ok := err.(*exec.ExitError); ok {
			if reason := gitReason(string(exit.Stderr)); reason != "" {
				return "", fmt.Errorf("git %s: %s", args[0], reason)
			}
		}
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}

// gitReason is the first diagnostic line, which says why (e.g. "Permission denied
// (publickey)"); later lines are generic advice and warnings are not the cause.
func gitReason(stderr string) string {
	for line := range strings.SplitSeq(SanitizeRepoError(stderr), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "warning:") && !strings.HasPrefix(line, "hint:") {
			return truncate(line, 300)
		}
	}
	return ""
}

// uploadFromCommit exports the commit (git archive: only versioned files) into a
// new upload, with the same analysis as a zip uploaded via the dashboard.
func (l *Lab) uploadFromCommit(ctx context.Context, p *Project, ref, requester, commit, message string) (*Upload, error) {
	u := &Upload{Project: p.Name, Requester: requester, DB: p.DB, CreatedAt: time.Now(),
		File: ref + "@" + commit[:7], Hash: commit[:12], Repository: p.ID, Commit: commit, Branch: ref, Message: message}
	dir, err := l.createUploadDir(u)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Upload, error) {
		os.RemoveAll(dir)
		return nil, err
	}
	codeDir := filepath.Join(dir, "codigo")
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "archive", "--format=tar", commit)
	cmd.Dir = filepath.Join(l.projectDir(p.ID), "repo")
	cmd.Env = append(os.Environ(), "GIT_ALLOW_PROTOCOL=")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fail(err)
	}
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	u.Size, err = extractTar(stdout, codeDir)
	if err == nil {
		// The tar end marker can precede the final bytes of padding.
		_, err = io.Copy(io.Discard, stdout)
	}
	if err != nil {
		// Extraction can stop before reading the archive; do not wait on a
		// writer that is blocked sending the remainder to this pipe.
		_ = stdout.Close()
		_ = cmd.Process.Kill()
	}
	if waitErr := cmd.Wait(); err == nil && waitErr != nil {
		err = fmt.Errorf("git archive: %w", waitErr)
	}
	if err != nil {
		return fail(err)
	}
	if _, err := os.Stat(filepath.Join(codeDir, "artisan")); err != nil {
		return fail(errors.New("o repositório não parece ser um projeto Laravel: não há o arquivo artisan na raiz"))
	}
	if err := l.finalizeUpload(u, dir, "", ""); err != nil {
		return fail(err)
	}
	return u, nil
}

// extractTar extracts git archive output with the same rules as zip: nothing outside
// the destination, no links and nothing recreated during build or containing secrets (.env).
func extractTar(r io.Reader, dest string) (int64, error) {
	tr := tar.NewReader(r)
	var total int64
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
		rel := path.Clean(h.Name)
		if rel == "." || h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if strings.HasPrefix(rel, "../") || rel == ".." || path.IsAbs(rel) {
			return total, fmt.Errorf("caminho inválido no repositório: %s", h.Name)
		}
		if ignoreInZip(rel) {
			continue
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		switch h.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(target, 0o755)
		case tar.TypeReg:
			total += h.Size
			if total > 3<<30 {
				return total, errors.New("o repositório passa de 3 GB")
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return total, err
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return total, err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return total, err
			}
		}
	}
}

// DeleteProject deletes the clone and configuration; uploads and runs remain.
func (l *Lab) DeleteProject(id string) error {
	if !projectID.MatchString(id) {
		return os.ErrNotExist
	}
	l.projectsMu.Lock()
	defer l.projectsMu.Unlock()
	if l.syncing == id {
		return errors.New("o projeto está sincronizando; tente de novo em instantes")
	}
	if err := l.DB.DeleteProject(id); err != nil {
		return err
	}
	return os.RemoveAll(l.projectDir(id))
}
