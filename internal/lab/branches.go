package lab

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// RepoBranch describes a branch published on the remote repository.
type RepoBranch struct {
	Name    string `json:"nome"`
	Commit  string `json:"commit"`
	Message string `json:"mensagem"`
	Author  string `json:"autor"`
	Date    string `json:"data"`
	Ready   bool   `json:"pronto"`
	// Checked: the commit was already inspected (an upload exists or someone verified the branch).
	Checked bool `json:"verificada"`
}

type RefCheck struct {
	Commit    string   `json:"commit"`
	Message   string   `json:"mensagem"`
	Author    string   `json:"autor"`
	Date      string   `json:"data"`
	Scenarios []string `json:"cenarios"`
	Setup     bool     `json:"montagem"`
	Seeder    bool     `json:"seeder"`
	Ready     bool     `json:"pronto"`
}

type branchCache struct {
	repo     string
	until    time.Time
	branches []RepoBranch
}

// ListBranches queries only remote references; metadata available in the local clone
// and upload existence are attached without fetching objects from the remote.
func (l *Lab) ListBranches(ctx context.Context, id string) ([]RepoBranch, error) {
	p, err := l.LoadProject(id)
	if err != nil {
		return nil, err
	}
	if l.Demo {
		branches := l.demoBranches(p)
		sortBranches(branches, p.DefaultBranch)
		return branches, nil
	}
	l.reposMu.Lock()
	defer l.reposMu.Unlock()
	c := l.branchCache[id]
	if c.repo != p.Repo || time.Now().After(c.until) {
		out, err := gitRemote(ctx, l.projectDir(id), p.Repo, "ls-remote", "--heads", "--", p.Repo)
		if err != nil {
			return nil, err
		}
		c = branchCache{repo: p.Repo, until: time.Now().Add(30 * time.Second), branches: []RepoBranch{}}
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && strings.HasPrefix(fields[1], "refs/heads/") {
				c.branches = append(c.branches, RepoBranch{Name: strings.TrimPrefix(fields[1], "refs/heads/"), Commit: fields[0]})
			}
		}
		if l.branchCache == nil {
			l.branchCache = make(map[string]branchCache)
		}
		l.branchCache[id] = c
		l.fetchMissingCommits(ctx, filepath.Join(l.projectDir(id), "repo"), p.Repo, c.branches)
	}
	result := append([]RepoBranch{}, c.branches...)
	repo := filepath.Join(l.projectDir(id), "repo")
	for i := range result {
		b := &result[i]
		if meta, err := commitMetadata(ctx, repo, b.Commit); err == nil {
			b.Message, b.Author, b.Date = meta.Message, meta.Author, meta.Date
		}
		upload, err := l.findCommitUpload(p, b.Commit)
		if err != nil {
			return nil, err
		}
		ready, checked := l.refChecks[id+" "+b.Commit]
		b.Ready, b.Checked = upload != nil || ready, upload != nil || checked
	}
	sortBranches(result, p.DefaultBranch)
	return result, nil
}

// maxBranchFetch bounds how many branches one listing brings into the clone.
const maxBranchFetch = 50

// fetchMissingCommits brings into the local clone the branch heads it does not have yet, so
// their dates order the list. Without a clone, or if the fetch fails, those branches go last.
func (l *Lab) fetchMissingCommits(ctx context.Context, repo, remote string, branches []RepoBranch) {
	if _, err := os.Stat(repo); err != nil {
		return
	}
	var refs []string
	for _, b := range branches {
		if len(refs) == maxBranchFetch {
			break
		}
		if _, err := git(ctx, repo, "cat-file", "-e", b.Commit+"^{commit}"); err != nil {
			refs = append(refs, "refs/heads/"+b.Name)
		}
	}
	if len(refs) == 0 {
		return
	}
	if _, err := gitRemote(ctx, repo, remote, append([]string{"fetch", "--no-tags", "--no-recurse-submodules", "--", remote}, refs...)...); err != nil {
		log.Printf("branches: datas dos commits novos: %v", err)
	}
}

// sortBranches puts the default branch first, then main/master and homolog, then the
// others from the most recent commit; branches without a known date go last, by name.
func sortBranches(list []RepoBranch, defaultBranch string) {
	rank := func(name string) int {
		if name == defaultBranch {
			return 0
		}
		switch strings.ToLower(name) {
		case "main", "master":
			return 1
		case "homolog", "homologacao", "homologação":
			return 2
		}
		return 3
	}
	date := func(b RepoBranch) (time.Time, bool) {
		t, err := time.Parse(time.RFC3339, b.Date)
		return t, err == nil
	}
	sort.SliceStable(list, func(i, j int) bool {
		if ri, rj := rank(list[i].Name), rank(list[j].Name); ri != rj {
			return ri < rj
		}
		ti, iok := date(list[i])
		tj, jok := date(list[j])
		if iok != jok {
			return iok
		}
		if iok && !ti.Equal(tj) {
			return ti.After(tj)
		}
		return list[i].Name < list[j].Name
	})
}

func commitMetadata(ctx context.Context, repo, commit string) (*RefCheck, error) {
	out, err := git(ctx, repo, "show", "-s", "--format=%H%x00%s%x00%an%x00%aI", commit)
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(out, "\x00", 4)
	if len(parts) != 4 {
		return nil, errors.New("metadados de commit inválidos")
	}
	return &RefCheck{Commit: parts[0], Message: parts[1], Author: parts[2], Date: parts[3], Scenarios: []string{}}, nil
}

// prepareRepository replaces old clones only after cloning succeeds.
func (l *Lab) prepareRepository(ctx context.Context, p *Project) (string, error) {
	dir := l.projectDir(p.ID)
	repo := filepath.Join(dir, "repo")
	bare, err := git(ctx, repo, "rev-parse", "--is-bare-repository")
	if err != nil || bare != "true" {
		tmp, err := os.MkdirTemp(dir, "clone-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(tmp)
		newRepo := filepath.Join(tmp, "repo")
		if _, err := gitRemote(ctx, dir, p.Repo, "clone", "--bare", "--no-local", "--", p.Repo, newRepo); err != nil {
			return "", err
		}
		oldRepo := filepath.Join(tmp, "antigo")
		if err := os.Rename(repo, oldRepo); err != nil && !os.IsNotExist(err) {
			return "", err
		}
		if err := os.Rename(newRepo, repo); err != nil {
			_ = os.Rename(oldRepo, repo)
			return "", err
		}
	}
	return repo, nil
}

func detectConvention(out string, v *RefCheck) {
	v.Scenarios = []string{}
	for _, name := range strings.Split(out, "\n") {
		switch {
		case name == "lab-carga/montagem.json":
			v.Setup = true
		case name == "database/seeders/LabCargaSeeder.php":
			v.Seeder = true
		case strings.HasPrefix(name, "lab-carga/") && !strings.Contains(strings.TrimPrefix(name, "lab-carga/"), "/") && strings.HasSuffix(name, ".js") && name != "lab-carga/lab.js":
			v.Scenarios = append(v.Scenarios, strings.TrimSuffix(strings.TrimPrefix(name, "lab-carga/"), ".js"))
		}
	}
	v.Ready = len(v.Scenarios) > 0
}

func (l *Lab) checkRef(ctx context.Context, p *Project, ref string) (*RefCheck, error) {
	if !safeBranch(ref) {
		return nil, errors.New("referência inválida")
	}
	if l.Demo {
		return l.demoRef(p, ref)
	}
	repo, err := l.prepareRepository(ctx, p)
	if err != nil {
		return nil, err
	}
	if _, err := gitRemote(ctx, repo, p.Repo, "fetch", "--no-tags", "--no-recurse-submodules", "--", p.Repo, ref); err != nil {
		return nil, err
	}
	commit, err := git(ctx, repo, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
	if err != nil {
		return nil, err
	}
	v, err := commitMetadata(ctx, repo, commit)
	if err != nil {
		return nil, err
	}
	tree, err := git(ctx, repo, "ls-tree", "-r", "--name-only", commit, "--", "lab-carga/", "database/seeders/")
	if err != nil {
		return nil, err
	}
	detectConvention(tree, v)
	if l.refChecks == nil {
		l.refChecks = make(map[string]bool)
	}
	l.refChecks[p.ID+" "+commit] = v.Ready
	return v, nil
}

// exampleDB reads DB_CONNECTION from the commit's .env.example; "" when absent or not supported.
func (l *Lab) exampleDB(ctx context.Context, id, commit string) string {
	if l.Demo {
		p, err := l.LoadProject(id)
		if err != nil {
			return ""
		}
		return p.DB
	}
	l.reposMu.Lock()
	defer l.reposMu.Unlock()
	out, err := git(ctx, filepath.Join(l.projectDir(id), "repo"), "show", commit+":.env.example")
	if err != nil {
		return ""
	}
	env, _, _ := parseEnv(strings.NewReader(out))
	if db := env["DB_CONNECTION"]; EngineNames[db] != "" {
		return db
	}
	return ""
}

// CheckRef fetches only the requested reference and inspects the commit tree.
func (l *Lab) CheckRef(ctx context.Context, id, ref string) (*RefCheck, error) {
	p, err := l.LoadProject(id)
	if err != nil {
		return nil, err
	}
	l.reposMu.Lock()
	defer l.reposMu.Unlock()
	return l.checkRef(ctx, p, ref)
}

func (l *Lab) findCommitUpload(p *Project, commit string) (*Upload, error) {
	var data []byte
	err := l.DB.DB.QueryRow(`SELECT dados FROM envios WHERE commit_sha = ? AND json_extract(dados, '$.repositorio') = ? ORDER BY criado_em DESC LIMIT 1`, commit, p.ID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var upload Upload
	if err := json.Unmarshal(data, &upload); err != nil {
		return nil, err
	}
	// The same project ID may be allocated after deleting a project.
	if upload.CreatedAt.Before(p.CreatedAt) {
		return nil, nil
	}
	return &upload, nil
}

// CreateRefUpload reuses the upload for the commit without modifying the branch persisted in it.
func (l *Lab) CreateRefUpload(ctx context.Context, id, ref, requester string) (*Upload, error) {
	p, err := l.LoadProject(id)
	if err != nil {
		return nil, err
	}
	l.reposMu.Lock()
	defer l.reposMu.Unlock()
	v, err := l.checkRef(ctx, p, ref)
	if err != nil {
		return nil, err
	}
	upload, err := l.findCommitUpload(p, v.Commit)
	if err != nil {
		return nil, err
	}
	if upload != nil {
		upload.Branch = ref
		return upload, nil
	}
	if !v.Ready {
		return nil, fmt.Errorf("esta referência ainda não tem testes de carga")
	}
	if l.Demo {
		return nil, errors.New("referência de demonstração sem envio sintético")
	}
	return l.uploadFromCommit(ctx, p, ref, requester, v.Commit, v.Message)
}
