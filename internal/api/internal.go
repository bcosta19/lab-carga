package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bcosta19/lab-carga/internal/backup"
	"github.com/bcosta19/lab-carga/internal/lab"
	"github.com/bcosta19/lab-carga/internal/version"
)

// LockPanel prevents restores and another panel while the database is open.
func LockPanel(root string) (func(), error) {
	dir := filepath.Join(root, "dados")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "painel.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("painel já está rodando ou restauração em andamento: %w", err)
	}
	return func() { syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

func preparePanel(root, address string) (net.Listener, string, func(), error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, "", nil, err
	}
	var random [32]byte
	if _, err = rand.Read(random[:]); err != nil {
		listener.Close()
		return nil, "", nil, err
	}
	token := hex.EncodeToString(random[:])
	port := listener.Addr().(*net.TCPAddr).Port
	data, err := json.Marshal(map[string]string{"endereco": fmt.Sprintf("http://127.0.0.1:%d", port), "token": token})
	if err != nil {
		listener.Close()
		return nil, "", nil, err
	}
	file := filepath.Join(root, "dados", "interno.json")
	if err = os.WriteFile(file, data, 0600); err != nil {
		listener.Close()
		return nil, "", nil, err
	}
	if err = os.Chmod(file, 0600); err != nil {
		listener.Close()
		os.Remove(file)
		return nil, "", nil, err
	}
	return listener, token, func() { listener.Close(); os.Remove(file) }, nil
}

func startBackup(ctx context.Context, l *lab.Lab) <-chan struct{} {
	return backup.Start(ctx, l.DB.DB, l.Root, l.Config.Backup)
}

func (p *panel) health(w http.ResponseWriter, r *http.Request) {
	draining, current := p.lab.DrainState()
	var running any
	if current != "" {
		running = current
	}
	var latest any
	var doneAt string
	var ok bool
	if p.lab.DB != nil && p.lab.DB.DB.QueryRowContext(r.Context(), "SELECT feito_em, ok FROM backups ORDER BY feito_em DESC, id DESC LIMIT 1").Scan(&doneAt, &ok) == nil {
		latest = map[string]any{"feito_em": doneAt, "ok": ok}
	}
	respondJSON(w, http.StatusOK, map[string]any{"ok": true, "versao": version.Version, "commit": version.Commit, "drenando": draining, "executando": running, "ultimo_backup": latest})
}

func (p *panel) internalAuthorized(r *http.Request) bool {
	return p.internalToken != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+p.internalToken)) == 1
}

func (p *panel) internalLive(w http.ResponseWriter, r *http.Request) {
	if !p.internalAuthorized(r) {
		http.Error(w, "não autorizado", http.StatusUnauthorized)
		return
	}
	p.live(w, r)
}

func (p *panel) drain(w http.ResponseWriter, r *http.Request) {
	if !p.internalAuthorized(r) {
		http.Error(w, "não autorizado", http.StatusUnauthorized)
		return
	}
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming indisponível", http.StatusInternalServerError)
		return
	}
	release := p.lab.StartDrain()
	defer release()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	fmt.Fprintln(w, "drenando")
	f.Flush()
	last := ""
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, current := p.lab.DrainState()
		line := "ocioso"
		if current != "" {
			line = "aguardando " + current
		}
		if line != last {
			if _, err := fmt.Fprintln(w, line); err != nil {
				return
			}
			f.Flush()
			last = line
		}
		select {
		case <-r.Context().Done():
			return
		case <-p.done:
			return
		case <-ticker.C:
		}
	}
}
