// Package update replaces the lab-carga binary with a published release from the panel:
// it finds the latest release on GitHub, downloads and verifies the binary, swaps it in
// place, restarts the process, and rolls back automatically when the new version does
// not start. It is the alternative to the self-hosted-runner deploy for machines where
// GitHub Actions or ghcr.io are unreachable.
package update

import (
	"context"
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/bcosta19/lab-carga/internal/migration"
	"github.com/bcosta19/lab-carga/internal/notify"
	"github.com/bcosta19/lab-carga/internal/version"
)

const (
	cacheTTL   = 10 * time.Minute
	checkEvery = 30 * time.Minute
	// The main CHANGELOG fetch has its own deadline; a failure is retried after a minute.
	mainNotesTimeout = 20 * time.Second
	mainNotesErrTTL  = time.Minute
	// maxChecksums caps checksums.txt.
	maxChecksums = 1 << 20
	binaryName   = "lab-carga"
)

// maxBinary caps the extracted binary and the downloaded archive (a variable for tests).
var maxBinary int64 = 200 << 20

// Error carries the HTTP status the panel answers and a pt-BR message.
type Error struct {
	Status int
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func conflict(format string, args ...any) error {
	return &Error{http.StatusConflict, fmt.Sprintf(format, args...)}
}

// Asset is a file attached to a release, as the GitHub API names its fields.
type Asset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Release is a published (non-draft, non-prerelease) release.
type Release struct {
	Tag         string `json:"tag"`
	Name        string `json:"nome"`
	PublishedAt string `json:"publicada_em"`
	URL         string `json:"url"`
	// Body is the release notes in Markdown; the API converts it to blocks.
	Body string `json:"-"`
	// Binary is the archive for this machine's architecture; nil when the release lacks it.
	Binary    *Asset `json:"-"`
	Checksums *Asset `json:"-"`
	// HasBinary tells the panel whether this release can be installed here.
	HasBinary bool `json:"com_binario"`
}

// Notifier is the part of notify.Service the update uses.
type Notifier interface {
	SendToRole(role, kind, title, link string)
}

// Queue is the part of the lab the update coordinates with.
type Queue interface {
	// Running reports whether a test is executing and how many wait in the queue.
	Running() (bool, int)
	// StartDrain stops new tests from starting until the returned function is called.
	StartDrain() func()
	// FreezeForUpdate refuses while a test runs (and, unless allowQueued, while tests are
	// queued) and blocks new runs until released.
	FreezeForUpdate(allowQueued bool) (func(), error)
}

// Service is the update engine of one panel.
type Service struct {
	Root string
	// Exe is the running executable, resolved once at startup (see ExecutablePath).
	Exe    string
	Queue  Queue
	Notify Notifier
	// Backup snapshots the database under the given name and returns the file.
	Backup func(ctx context.Context, name string) (string, error)
	// Schema reads the schema version of the open database.
	Schema func(ctx context.Context) (int, error)
	// Restart shuts the panel down and re-executes the (now replaced) binary.
	Restart func()
	// Context bounds the scheduled update; nil means the process lifetime.
	Context context.Context
	// GitHubToken returns the Relatos connection token when it points at repo,
	// or "". Used when LAB_UPDATE_GITHUB_TOKEN is not set.
	GitHubToken func(ctx context.Context, repo string) (string, error)

	upstream      *http.Client
	upstreamToken string

	// Replaceable in tests.
	inContainer  func() bool
	verify       func(ctx context.Context, binary, wantVersion string) error
	arch         string
	current      string
	pollEvery    time.Duration
	restartDelay time.Duration

	mu       sync.Mutex
	cached   *Release
	cachedAt time.Time
	// CHANGELOG.md of the default branch (or the error reading it), cached like the releases;
	// mainNotesWait is closed when the fetch in progress, shared by every caller, ends.
	mainNotes     string
	mainNotesErr  error
	mainNotesAt   time.Time
	mainNotesWait chan struct{}
	phase         phase
	scheduled     *scheduled
	announce      sync.Mutex
}

// New builds the service for a panel; fill the remaining fields before use.
func New(root, exe string) *Service {
	return &Service{
		Root:          root,
		Exe:           exe,
		Context:       context.Background(),
		upstream:      newUpstreamClient(),
		upstreamToken: strings.TrimSpace(os.Getenv("LAB_UPDATE_GITHUB_TOKEN")),
		inContainer:   runningInContainer,
		verify:        runVersion,
		arch:          runtime.GOARCH,
		current:       version.Version,
		pollEvery:     2 * time.Second,
		restartDelay:  time.Second,
	}
}

func (s *Service) dir() string { return filepath.Join(s.Root, "dados", "atualizacao") }

// ExecutablePath is the path of the running binary. After the file is replaced, Linux
// reports it with a " (deleted)" suffix, so call it before any update, at process start.
func ExecutablePath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(exe, " (deleted)"), nil
}

func runningInContainer() bool {
	for _, marker := range []string{"/.dockerenv", "/run/.containerenv"} {
		if _, err := os.Stat(marker); err == nil {
			return true
		}
	}
	return os.Getenv("container") != ""
}

// Support says whether this installation can update itself.
type Support struct {
	OK     bool   `json:"ok"`
	Reason string `json:"motivo,omitempty"`
}

// Support checks for a binary install the panel can replace; containers get their
// versions from the image.
func (s *Service) Support() Support {
	if s.inContainer() {
		return Support{Reason: "Este laboratório roda em um container: as versões chegam pela imagem, pelo deploy da release (workflow Deploy ou scripts/deploy.sh). Atualizar pelo painel vale só para a instalação do binário (scripts/instalar.sh)."}
	}
	if s.Exe == "" {
		return Support{Reason: "Não foi possível localizar o executável do lab-carga."}
	}
	dir := filepath.Dir(s.Exe)
	probe, err := os.CreateTemp(dir, ".lab-carga-teste-*")
	if err != nil {
		return Support{Reason: fmt.Sprintf("O painel não consegue gravar em %s, onde fica o executável; atualize pelo scripts/instalar.sh.", dir)}
	}
	probe.Close()
	os.Remove(probe.Name())
	return Support{OK: true}
}

// parseVersion reads X.Y.Z with an optional leading "v".
var versionRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

func parseVersion(v string) ([3]int, bool) {
	m := versionRe.FindStringSubmatch(v)
	if m == nil {
		return [3]int{}, false
	}
	var out [3]int
	for i := range out {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}

func compareVersions(a, b [3]int) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Newer reports whether tag is a later version than current; development builds
// ("dev", not X.Y.Z) count as older than every release.
func Newer(tag, current string) bool {
	t, ok := parseVersion(tag)
	if !ok {
		return false
	}
	c, ok := parseVersion(current)
	return !ok || compareVersions(t, c) > 0
}

// Released reports whether v is a release version (X.Y.Z), not a development build.
func Released(v string) bool {
	_, ok := parseVersion(v)
	return ok
}

type githubRelease struct {
	TagName     string  `json:"tag_name"`
	Name        string  `json:"name"`
	Body        string  `json:"body"`
	PublishedAt string  `json:"published_at"`
	Draft       bool    `json:"draft"`
	Prerelease  bool    `json:"prerelease"`
	Assets      []Asset `json:"assets"`
}

// Latest returns the newest published release, from the cache unless force is set or
// the cache is older than 10 minutes. It returns nil without error when the repository
// has no published release.
func (s *Service) Latest(ctx context.Context, force bool) (*Release, error) {
	s.mu.Lock()
	if !force && s.cached != nil && time.Since(s.cachedAt) < cacheTTL {
		r := s.cached
		s.mu.Unlock()
		return r, nil
	}
	s.mu.Unlock()
	var list []githubRelease
	if err := s.upstreamJSON(ctx, "/releases?per_page=30", &list); err != nil {
		return nil, fmt.Errorf("consultar as releases no GitHub: %w", err)
	}
	var best *githubRelease
	var bestVersion [3]int
	for i := range list {
		r := &list[i]
		v, ok := parseVersion(r.TagName)
		if r.Draft || r.Prerelease || !ok {
			continue
		}
		if best == nil || compareVersions(v, bestVersion) > 0 {
			best, bestVersion = r, v
		}
	}
	var release *Release
	if best != nil {
		release = &Release{Tag: best.TagName, Name: best.Name, PublishedAt: best.PublishedAt, URL: upstreamWeb + "/releases/tag/" + best.TagName, Body: best.Body}
		binary := fmt.Sprintf("lab-carga-%s-linux-%s.tar.gz", best.TagName, s.arch)
		for i := range best.Assets {
			asset := &best.Assets[i]
			switch asset.Name {
			case binary:
				if release.Binary != nil || !validAsset(asset, maxBinary) {
					return nil, fmt.Errorf("metadados inválidos para %s na release %s", binary, best.TagName)
				}
				release.Binary = asset
			case "checksums.txt":
				if release.Checksums != nil || !validAsset(asset, maxChecksums) {
					return nil, fmt.Errorf("metadados inválidos para checksums.txt na release %s", best.TagName)
				}
				release.Checksums = asset
			}
		}
		release.HasBinary = release.Binary != nil && release.Checksums != nil
		if release.HasBinary && release.Binary.ID == release.Checksums.ID {
			return nil, fmt.Errorf("arquivos com o mesmo ID na release %s", best.TagName)
		}
	}
	s.mu.Lock()
	s.cached, s.cachedAt = release, time.Now()
	s.mu.Unlock()
	return release, nil
}

func validAsset(asset *Asset, limit int64) bool {
	return asset.ID > 0 && asset.Size > 0 && asset.Size <= limit
}

// Notes returns the Markdown notes of the cached latest release.
func (s *Service) Notes() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cached == nil {
		return ""
	}
	return s.cached.Body
}

// MainChangelog returns the CHANGELOG.md of the repository's default branch: what was merged
// after the installed version, released or not. One fetch at a time serves every caller,
// bounded by its own deadline rather than theirs; the text is kept for 10 minutes and an
// error for 1, so an unreachable GitHub neither slows every page nor hides the notes for long.
func (s *Service) MainChangelog(ctx context.Context) (string, error) {
	s.mu.Lock()
	ttl := cacheTTL
	if s.mainNotesErr != nil {
		ttl = mainNotesErrTTL
	}
	if !s.mainNotesAt.IsZero() && time.Since(s.mainNotesAt) < ttl {
		text, err := s.mainNotes, s.mainNotesErr
		s.mu.Unlock()
		return text, err
	}
	wait := s.mainNotesWait
	if wait == nil {
		wait = make(chan struct{})
		s.mainNotesWait = wait
		go s.refreshMainChangelog(wait)
	}
	s.mu.Unlock()
	select {
	case <-wait:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.mainNotes, s.mainNotesErr
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (s *Service) refreshMainChangelog(done chan struct{}) {
	parent := s.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, mainNotesTimeout)
	defer cancel()
	text, err := s.fetchMainChangelog(ctx)
	s.mu.Lock()
	s.mainNotes, s.mainNotesErr, s.mainNotesAt, s.mainNotesWait = text, err, time.Now(), nil
	s.mu.Unlock()
	close(done)
}

func (s *Service) fetchMainChangelog(ctx context.Context) (string, error) {
	var file struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := s.upstreamJSON(ctx, "/contents/CHANGELOG.md", &file); err != nil {
		return "", fmt.Errorf("ler o CHANGELOG.md no GitHub: %w", err)
	}
	if file.Encoding != "base64" {
		return "", fmt.Errorf("CHANGELOG.md no GitHub com codificação inesperada %q", file.Encoding)
	}
	b, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
	if err != nil {
		return "", fmt.Errorf("CHANGELOG.md no GitHub: %w", err)
	}
	return string(b), nil
}

// Status is what the panel shows.
type Status struct {
	Current     string     `json:"versao"`
	Support     Support    `json:"suporte"`
	Latest      *Release   `json:"ultima"`
	Available   bool       `json:"disponivel"`
	QueryError  string     `json:"erro_consulta,omitempty"`
	Prepared    bool       `json:"preparada"`
	Preparing   bool       `json:"preparando"`
	Scheduled   *Scheduled `json:"agendada"`
	Applying    bool       `json:"aplicando"`
	ImportBlock bool       `json:"importacao_pendente"`
	Last        *Outcome   `json:"ultima_atualizacao"`
}

// Status gathers the installed version, the latest release and the update progress.
func (s *Service) Status(ctx context.Context, force bool) Status {
	st := Status{Current: s.current, Support: s.Support()}
	if st.Support.OK {
		release, err := s.Latest(ctx, force)
		switch {
		case err != nil:
			st.QueryError = err.Error()
		case release != nil:
			st.Latest = release
			st.Available = Newer(release.Tag, s.current)
			st.Prepared = release.HasBinary && s.prepared(release.Tag) != nil
		}
	}
	s.mu.Lock()
	st.Preparing, st.Applying = s.phase == phasePreparing, s.phase == phaseApplying
	if s.scheduled != nil {
		sc := s.scheduled.Scheduled
		st.Scheduled = &sc
	}
	s.mu.Unlock()
	if pending, err := migration.PendingImport(s.Root); err == nil && pending != nil {
		st.ImportBlock = true
	}
	st.Last, _ = readOutcome(s.dir())
	return st
}

// Scheduled is an update waiting for the running test to finish.
type Scheduled struct {
	Tag   string `json:"tag"`
	By    string `json:"por"`
	Since string `json:"desde"`
}

// phase is the in-memory state of the Service, guarded by Service.mu.
//
// Legal transitions:
//
//	idle      -> preparing  Prepare starts
//	preparing -> idle       Prepare returns
//	idle      -> applying   Apply(ApplyNow)
//	idle      -> scheduled  Apply(ApplyAfterTest)
//	scheduled -> idle       Cancel, or the service context ends
//	scheduled -> applying   the running test ended and the queue is frozen
//	applying  -> idle       the install failed
//
// A successful install stays in applying until the process is replaced.
type phase int

const (
	phaseIdle phase = iota
	phasePreparing
	phaseScheduled
	phaseApplying
)

// scheduled is the payload of phaseScheduled. It stays set while a scheduled
// update is being installed and is cleared when that install ends.
type scheduled struct {
	Scheduled
	cancel context.CancelFunc
}

// Busy reports whether an update is scheduled or being applied; imports must wait.
func (s *Service) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phase == phaseScheduled || s.phase == phaseApplying
}

// checkImport refuses updates while an import is staged or confirmed.
func (s *Service) checkImport() error {
	pending, err := migration.PendingImport(s.Root)
	if err != nil {
		return err
	}
	if pending != nil {
		return conflict("Há uma importação de estado preparada: aplique ou cancele a importação antes de atualizar.")
	}
	return nil
}

// target validates tag against the latest release and returns it.
func (s *Service) target(ctx context.Context, tag string) (*Release, error) {
	if sup := s.Support(); !sup.OK {
		return nil, conflict("%s", sup.Reason)
	}
	release, err := s.Latest(ctx, false)
	if err != nil {
		return nil, &Error{http.StatusBadGateway, err.Error()}
	}
	if release == nil || release.Tag != tag {
		return nil, &Error{http.StatusBadRequest, "A versão pedida não é a última release publicada; atualize a página."}
	}
	if !Newer(release.Tag, s.current) {
		return nil, conflict("O laboratório já está na versão %s ou numa mais nova.", s.current)
	}
	if !release.HasBinary {
		return nil, conflict("A release %s não traz o binário para %s e o checksums.txt.", release.Tag, s.arch)
	}
	return release, nil
}

// Run checks for a new release now and every 30 minutes, telling the maintainers once
// per tag, and announces the result of the last update. It returns when ctx ends.
func (s *Service) Run(ctx context.Context) {
	s.AnnounceOutcome()
	s.check(ctx)
	ticker := time.NewTicker(checkEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.check(ctx)
		}
	}
}

func (s *Service) check(ctx context.Context) {
	if !s.Support().OK {
		return
	}
	release, err := s.Latest(ctx, true)
	if err != nil {
		log.Printf("atualização: %v", err)
		return
	}
	if release == nil || !release.HasBinary || !Newer(release.Tag, s.current) {
		return
	}
	file := filepath.Join(s.dir(), "avisada")
	if b, err := os.ReadFile(file); err == nil && strings.TrimSpace(string(b)) == release.Tag {
		return
	}
	if s.Notify != nil {
		s.Notify.SendToRole("mantenedor", notify.KindUpdate, "Nova versão "+release.Tag+" disponível", "/servidor")
	}
	if err := os.MkdirAll(s.dir(), 0o755); err == nil {
		err = writeFileAtomic(file, []byte(release.Tag+"\n"), 0o644)
		if err != nil {
			log.Printf("atualização: registrar aviso: %v", err)
		}
	}
}
