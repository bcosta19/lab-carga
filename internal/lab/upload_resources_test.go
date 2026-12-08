package lab

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractPreservesEmailComponentsWithoutDependenciesOrSecrets(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "app.zip")
	f, _ := os.Create(file)
	z := zip.NewWriter(f)
	names := []string{"artisan", "composer.json", "resources/views/vendor/mail/html/dados.blade.php", "resources/views/vendor/mail/text/dados.blade.php", "public/vendor/icone.svg", "vendor/autoload.php", "node_modules/lib/index.js", ".env"}
	for _, n := range names {
		w, err := z.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte("teste"))
	}
	z.Close()
	f.Close()
	dest := filepath.Join(dir, "extraido")
	if err := extractZip(file, dest, true); err != nil {
		t.Fatal(err)
	}
	for i, n := range names {
		_, err := os.Stat(filepath.Join(dest, n))
		if i < 5 && err != nil {
			t.Fatalf("recurso removido: %s", n)
		}
		if i >= 5 && err == nil {
			t.Fatalf("dependência/segredo incluído: %s", n)
		}
	}
}
