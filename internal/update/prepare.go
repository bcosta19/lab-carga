package update

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// preparedInfo is dados/atualizacao/<tag>/preparado.json: a downloaded, verified binary.
type preparedInfo struct {
	Source     string `json:"origem"`
	Tag        string `json:"tag"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"tamanho"`
	PreparedAt string `json:"preparado_em"`
}

func (s *Service) tagDir(tag string) string { return filepath.Join(s.dir(), tag) }

// prepared returns the record of the verified binary for tag, or nil.
func (s *Service) prepared(tag string) *preparedInfo {
	var info preparedInfo
	if ok, err := readJSON(filepath.Join(s.tagDir(tag), "preparado.json"), &info); !ok || err != nil || info.Tag != tag || info.Source != upstreamWeb {
		return nil
	}
	if _, err := os.Stat(filepath.Join(s.tagDir(tag), binaryName)); err != nil {
		return nil
	}
	return &info
}

// Prepare downloads the release archive and checksums into dados/atualizacao/<tag>/,
// verifies the checksum and extracts only the binary. It never executes the download.
func (s *Service) Prepare(ctx context.Context, tag string) error {
	if err := s.checkImport(); err != nil {
		return err
	}
	release, err := s.target(ctx, tag)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.phase != phaseIdle {
		s.mu.Unlock()
		return conflict("Já há um preparo, uma atualização ou um agendamento em andamento.")
	}
	s.phase = phasePreparing
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.phase = phaseIdle
		s.mu.Unlock()
	}()

	if err := s.cleanOld(tag); err != nil {
		return err
	}
	dir := s.tagDir(tag)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	fail := func(err error) error {
		os.RemoveAll(dir)
		return err
	}

	var checksums strings.Builder
	if err := s.downloadAsset(ctx, tag, release.Checksums, &checksums, maxChecksums); err != nil {
		return fail(&Error{http.StatusBadGateway, "Baixar o checksums.txt falhou: " + err.Error()})
	}
	want, err := checksumFor(checksums.String(), release.Binary.Name)
	if err != nil {
		return fail(err)
	}

	archive := filepath.Join(dir, release.Binary.Name)
	sum, err := downloadFile(func(w io.Writer) error { return s.downloadAsset(ctx, tag, release.Binary, w, maxBinary) }, archive)
	if err != nil {
		return fail(&Error{http.StatusBadGateway, "Baixar a release falhou: " + err.Error()})
	}
	if sum != want {
		return fail(&Error{http.StatusUnprocessableEntity, "O checksum do arquivo baixado não confere com o checksums.txt da release; nada foi instalado."})
	}

	binary := filepath.Join(dir, binaryName)
	size, extractSum, err := extractBinary(archive, binary)
	if err != nil {
		return fail(&Error{http.StatusUnprocessableEntity, err.Error()})
	}
	os.Remove(archive)
	info := preparedInfo{Source: upstreamWeb, Tag: tag, SHA256: extractSum, Size: size, PreparedAt: time.Now().UTC().Format(time.RFC3339)}
	if err := writeJSON(filepath.Join(dir, "preparado.json"), info); err != nil {
		return fail(err)
	}
	return nil
}

// cleanOld removes directories of other releases prepared earlier.
func (s *Service) cleanOld(keep string) error {
	entries, err := os.ReadDir(s.dir())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() && e.Name() != keep && versionRe.MatchString(e.Name()) {
			os.RemoveAll(filepath.Join(s.dir(), e.Name()))
		}
	}
	return nil
}

// checksumFor finds name in sha256sum output; the archive must be listed.
func checksumFor(text, name string) (string, error) {
	scanner := bufio.NewScanner(strings.NewReader(text))
	var want string
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 {
			continue
		}
		if strings.TrimPrefix(fields[1], "*") != name {
			continue
		}
		sum := strings.ToLower(fields[0])
		if raw, err := hex.DecodeString(sum); err != nil || len(raw) != sha256.Size {
			return "", &Error{http.StatusUnprocessableEntity, "O checksums.txt da release traz um valor inválido para " + name + "."}
		}
		if want != "" {
			return "", &Error{http.StatusUnprocessableEntity, "O checksums.txt da release lista " + name + " mais de uma vez."}
		}
		want = sum
	}
	if err := scanner.Err(); err != nil {
		return "", &Error{http.StatusUnprocessableEntity, "O checksums.txt da release é inválido."}
	}
	if want != "" {
		return want, nil
	}
	return "", &Error{http.StatusUnprocessableEntity, "O checksums.txt da release não lista " + name + "; por segurança nada foi instalado."}
}

// downloadFile writes the download to path and returns its SHA-256.
func downloadFile(fetch func(io.Writer) error, path string) (string, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	err = fetch(io.MultiWriter(f, hash))
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// extractBinary copies only the regular file "lab-carga" from the tar.gz to dest (0755)
// and returns its size and SHA-256. Entries that escape the archive root, links and
// devices are refused, and the decompressed size is capped.
func extractBinary(archive, dest string) (int64, string, error) {
	f, err := os.Open(archive)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return 0, "", errors.New("A release baixada não é um .tar.gz válido.")
	}
	defer gz.Close()
	// The cap on everything read from the gzip stream (tar headers included) also bounds skipped entries.
	tr := tar.NewReader(&capReader{r: gz, left: 2*maxBinary + 1<<20})
	found := false
	var size int64
	var sum string
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return 0, "", fmt.Errorf("O arquivo da release está corrompido ou grande demais: %v", err)
		}
		name := strings.TrimPrefix(hdr.Name, "./")
		if !safeEntryName(name) {
			return 0, "", fmt.Errorf("O arquivo da release tem uma entrada insegura (%q); nada foi instalado.", hdr.Name)
		}
		if name != binaryName {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return 0, "", errors.New("A entrada lab-carga da release não é um arquivo regular.")
		}
		if hdr.Size <= 0 || hdr.Size > maxBinary {
			return 0, "", fmt.Errorf("O binário da release tem tamanho inválido (%d bytes).", hdr.Size)
		}
		if found {
			return 0, "", errors.New("A release traz o lab-carga duas vezes.")
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
		if err != nil {
			return 0, "", err
		}
		hash := sha256.New()
		n, err := io.Copy(io.MultiWriter(out, hash), io.LimitReader(tr, maxBinary+1))
		if err == nil {
			err = out.Sync()
		}
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
		if err == nil && n != hdr.Size {
			err = errors.New("tamanho do binário não confere com o arquivo")
		}
		if err != nil {
			os.Remove(dest)
			return 0, "", err
		}
		if err := os.Chmod(dest, 0o755); err != nil {
			return 0, "", err
		}
		found, size, sum = true, n, hex.EncodeToString(hash.Sum(nil))
	}
	if !found {
		return 0, "", errors.New("A release não traz o binário lab-carga.")
	}
	return size, sum, nil
}

// safeEntryName accepts plain relative names without parent references.
func safeEntryName(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, `\`) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

// capReader fails after reading left bytes.
type capReader struct {
	r    io.Reader
	left int64
}

func (c *capReader) Read(b []byte) (int, error) {
	if c.left <= 0 {
		return 0, errors.New("conteúdo descompactado maior que o limite")
	}
	if int64(len(b)) > c.left {
		b = b[:c.left]
	}
	n, err := c.r.Read(b)
	c.left -= int64(n)
	return n, err
}

// runVersion runs "<binary> versao" and requires it to print the wanted version.
func runVersion(ctx context.Context, binary, want string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "versao")
	cmd.Dir = filepath.Dir(binary)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("O binário baixado não executou nesta máquina (%v); nada foi instalado.", err)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if got, ok := strings.CutPrefix(line, "versão:"); ok {
			if got = strings.TrimSpace(got); got != want {
				return fmt.Errorf("O binário baixado informa a versão %s, mas a release é %s; nada foi instalado.", got, want)
			}
			return nil
		}
	}
	return errors.New("O binário baixado não informou a versão; nada foi instalado.")
}

func readJSON(file string, v any) (bool, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func writeJSON(file string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(file, append(b, '\n'), 0o644)
}
