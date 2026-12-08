package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bcosta19/lab-carga/internal/notify"
)

// When to apply.
const (
	ApplyNow       = "agora"
	ApplyAfterTest = "apos_teste"
)

// Apply installs the prepared binary of tag and restarts the panel. With ApplyNow the
// lab must be idle; with ApplyAfterTest it stops new tests from starting, waits for the
// running one to finish (queued tests stay queued and resume after the restart) and then
// installs, until Cancel.
func (s *Service) Apply(ctx context.Context, tag, when, by string) error {
	if when != ApplyNow && when != ApplyAfterTest {
		return &Error{http.StatusBadRequest, `Informe quando: "agora" ou "apos_teste".`}
	}
	if err := s.checkImport(); err != nil {
		return err
	}
	if _, err := s.target(ctx, tag); err != nil {
		return err
	}
	if s.prepared(tag) == nil {
		return conflict("A versão %s ainda não foi preparada: use Preparar antes de atualizar.", tag)
	}
	s.mu.Lock()
	if s.phase != phaseIdle {
		s.mu.Unlock()
		return conflict("Já há um preparo, uma atualização ou um agendamento em andamento.")
	}
	if when == ApplyNow {
		s.phase = phaseApplying
		s.mu.Unlock()
		release, err := s.Queue.FreezeForUpdate(false)
		if err != nil {
			s.setPhase(phaseIdle)
			return conflict("%s", err.Error())
		}
		if err := s.install(ctx, tag, by); err != nil {
			release()
			s.setPhase(phaseIdle)
			return err
		}
		s.restartSoon()
		return nil
	}
	runCtx, cancel := context.WithCancel(s.Context)
	s.phase = phaseScheduled
	s.scheduled = &scheduled{Scheduled: Scheduled{Tag: tag, By: by, Since: time.Now().UTC().Format(time.RFC3339)}, cancel: cancel}
	s.mu.Unlock()
	go s.waitAndInstall(runCtx, tag, by, s.Queue.StartDrain())
	return nil
}

func (s *Service) setPhase(p phase) {
	s.mu.Lock()
	s.phase = p
	s.mu.Unlock()
}

// Cancel withdraws the scheduled update and lets the queue start tests again.
func (s *Service) Cancel() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == phaseApplying {
		return conflict("A atualização já começou e não pode mais ser cancelada.")
	}
	if s.phase != phaseScheduled {
		return conflict("Nenhuma atualização agendada.")
	}
	s.scheduled.cancel()
	return nil
}

// waitAndInstall waits for the running test, then installs. drainRelease is released
// unless the install succeeded: the restart is then what frees the queue.
func (s *Service) waitAndInstall(ctx context.Context, tag, by string, drainRelease func()) {
	var freeze func()
	finish := func(err error) {
		s.mu.Lock()
		cancel := s.scheduled.cancel
		s.scheduled = nil
		s.phase = phaseIdle
		s.mu.Unlock()
		cancel()
		if err == nil {
			return
		}
		if freeze != nil {
			freeze()
		}
		drainRelease()
		if !errors.Is(err, context.Canceled) {
			log.Printf("atualização agendada para %s falhou: %v", tag, err)
			if s.Notify != nil {
				s.Notify.SendToRole("mantenedor", notify.KindUpdateFailed, fmt.Sprintf("A atualização para %s não pôde ser aplicada: %v", tag, err), "/servidor")
			}
		}
	}
	ticker := time.NewTicker(s.pollEvery)
	defer ticker.Stop()
	for {
		running, _ := s.Queue.Running()
		if !running {
			// Nothing is executing and the drain keeps the next test from starting.
			var err error
			if freeze, err = s.Queue.FreezeForUpdate(true); err == nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			finish(ctx.Err())
			return
		case <-ticker.C:
		}
	}
	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		finish(ctx.Err())
		return
	}
	s.phase = phaseApplying
	s.mu.Unlock()
	if err := s.install(ctx, tag, by); err != nil {
		finish(err)
		return
	}
	// The process is about to be replaced; keep the drain and the freeze until then.
	s.mu.Lock()
	cancel := s.scheduled.cancel
	s.scheduled = nil
	s.mu.Unlock()
	cancel()
	s.restartSoon()
}

func (s *Service) restartSoon() {
	go func() {
		time.Sleep(s.restartDelay)
		if s.Restart != nil {
			s.Restart()
		}
	}()
}

// install rechecks the hash, verifies the binary's version, then backs up the
// database and swaps the executable atomically. The caller restarts the process.
func (s *Service) install(ctx context.Context, tag, by string) error {
	target := strings.TrimPrefix(tag, "v")
	info := s.prepared(tag)
	if info == nil {
		return conflict("A versão %s ainda não foi preparada: use Preparar antes de atualizar.", tag)
	}
	binary := filepath.Join(s.tagDir(tag), binaryName)
	sum, err := fileSHA256(binary)
	if err != nil {
		return err
	}
	if sum != info.SHA256 {
		return conflict("O binário preparado mudou desde o preparo; prepare a versão de novo.")
	}
	if err := s.verify(ctx, binary, target); err != nil {
		return &Error{http.StatusUnprocessableEntity, err.Error()}
	}
	schema, err := s.Schema(ctx)
	if err != nil {
		return fmt.Errorf("ler a versão do esquema do banco: %w", err)
	}
	backupFile, err := s.Backup(ctx, "pre-"+target)
	if err != nil {
		return fmt.Errorf("backup antes de atualizar: %w", err)
	}

	exe := s.Exe
	previous := exe + ".anterior"
	marker := Marker{
		Target: target, Previous: s.current, Executable: exe, PreviousBinary: previous,
		Backup: backupFile, PreviousSchema: schema, CreatedAt: time.Now().UTC().Format(time.RFC3339), By: by,
	}
	if err := os.MkdirAll(s.dir(), 0o755); err != nil {
		return err
	}
	if err := writeJSON(markerFile(s.Root), marker); err != nil {
		return err
	}
	if err := s.swap(binary, exe, previous); err != nil {
		os.Remove(markerFile(s.Root))
		return err
	}
	log.Printf("atualização para %s instalada por %s: reiniciando o painel", tag, by)
	return nil
}

// swap keeps the running binary as previous and replaces exe with the new one. Both
// copies are written next to exe and renamed, so a crash leaves a whole binary behind.
func (s *Service) swap(newBinary, exe, previous string) error {
	if err := copyFile(exe, previous, 0o755); err != nil {
		return fmt.Errorf("guardar o binário atual: %w", err)
	}
	if err := copyFile(newBinary, exe, 0o755); err != nil {
		return fmt.Errorf("instalar o binário novo: %w", err)
	}
	return nil
}

// copyFile writes src to dst through a temporary file in dst's directory, fsyncs the
// file and the directory, and renames atomically.
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".lab-carga-novo-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = io.Copy(tmp, in)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(name, dst)
	}
	if err != nil {
		os.Remove(name)
		return err
	}
	return syncDir(dir)
}

func fileSHA256(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// writeFileAtomic writes through a temporary file, fsyncs and renames.
func writeFileAtomic(file string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(file)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(name, file)
	}
	if err != nil {
		os.Remove(name)
		return err
	}
	return syncDir(dir)
}
