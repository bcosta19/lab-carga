package database

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIdempotentMigrationsAndFutureVersion(t *testing.T) {
	root := t.TempDir()
	b, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err = b.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err = b.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err = b.DB.Exec("UPDATE schema_migrations SET version=999"); err != nil {
		t.Fatal(err)
	}
	if err = b.Migrate(); err == nil || !strings.Contains(err.Error(), "banco criado por uma versão mais nova do lab-carga") {
		t.Fatalf("future version: %v", err)
	}
}

// Databases created before golang-migrate only have PRAGMA user_version; their schema must not be recreated.
func TestLegacyUserVersionBridge(t *testing.T) {
	root := t.TempDir()
	b, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.DB.Exec(fmt.Sprintf("DROP TABLE schema_migrations; PRAGMA user_version=%d", latest)); err != nil {
		t.Fatal(err)
	}
	if err = b.Migrate(); err != nil {
		t.Fatal(err)
	}
	var version int
	if err = b.DB.QueryRow("SELECT version FROM schema_migrations").Scan(&version); err != nil || version != latest {
		t.Fatalf("version %d: %v", version, err)
	}
}

func TestLegacyImportAtomicAndIdempotent(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"projetos/p/projeto.json":    `{"id":"p","nome":"P","criado_em":"2024-01-01T00:00:00Z"}`,
		"envios/e/envio.json":        `{"id":"e","projeto":"P","commit":"abc","criado_em":"2024-01-02T00:00:00Z"}`,
		"execucoes/x/execucao.json":  `{"id":"x","envio":"e","projeto":"P","status":"na fila","criada_em":"2024-01-03T00:00:00Z"}`,
		"execucoes/x/relatorio.json": `{"gerado_em":"2024-01-03T00:00:00Z"}`,
	}
	for name, content := range files {
		path := filepath.Join(root, "dados", name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = b.LoadProject("p"); err != nil {
		t.Fatal(err)
	}
	if _, err = b.LoadUpload("e"); err != nil {
		t.Fatal(err)
	}
	if _, err = b.LoadRun("x"); err != nil {
		t.Fatal(err)
	}
	if _, err = b.LoadReport("x"); err != nil {
		t.Fatal(err)
	}
	if err = b.DeleteProject("p"); err != nil {
		t.Fatal(err)
	}
	if err = b.Close(); err != nil {
		t.Fatal(err)
	}
	b, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err = b.LoadProject("p"); !os.IsNotExist(err) {
		t.Fatalf("deleted project resurrected: %v", err)
	}
	if _, err = os.Stat(filepath.Join(root, "dados", "projetos", "p", "projeto.json")); err != nil {
		t.Fatal(err)
	}
}

func TestRunUserSourceOfTruth(t *testing.T) {
	b, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	_, err = b.DB.Exec(`INSERT INTO usuarios(id,login,nome,senha_hash,papel,ativo,criado_em,atualizado_em) VALUES(1,'dev','Dev','hash','dev',1,'2024','2024')`)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(`{"id":"x","envio":"e","status":"fila","usuario_id":1,"criada_em":"2024-01-01T00:00:00Z"}`)
	if err = b.SaveRun(data); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err = b.DB.QueryRow("SELECT usuario_id FROM execucoes WHERE id='x'").Scan(&id); err != nil || id != 1 {
		t.Fatalf("user not saved: %d %v", id, err)
	}
	if _, err = b.DB.Exec("DELETE FROM usuarios WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	loaded, err := b.LoadRun("x")
	if err != nil {
		t.Fatal(err)
	}
	listed, err := b.ListRuns("fila")
	if err != nil || len(listed) != 1 {
		t.Fatalf("listing: %v %v", listed, err)
	}
	for _, d := range [][]byte{loaded, listed[0]} {
		var rec struct {
			UserID int64 `json:"usuario_id"`
		}
		if err = json.Unmarshal(d, &rec); err != nil || rec.UserID != 0 {
			t.Fatalf("removed user resurrected: %s %v", d, err)
		}
	}
	if err = b.SaveRun(data); err != nil {
		t.Fatal(err)
	}
	loaded, err = b.LoadRun("x")
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		UserID int64 `json:"usuario_id"`
	}
	if err = json.Unmarshal(loaded, &rec); err != nil || rec.UserID != 0 {
		t.Fatalf("removed user resurrected on stale save: %s %v", loaded, err)
	}
}

func TestSchemaChecksPreserveExpressions(t *testing.T) {
	reference := `CREATE TABLE usuarios (papel TEXT CHECK (papel IN ('admin','dev')))`
	formatted := "CREATE TABLE usuarios (papel TEXT check /* explicação */ ( papel\n IN ('admin', 'dev') ))"
	if schemaChecks(reference) != schemaChecks(formatted) {
		t.Fatal("formatting changed a CHECK constraint")
	}
	for _, changed := range []string{
		`CREATE TABLE usuarios (papel TEXT CHECK (0))`,
		`CREATE TABLE usuarios (papel TEXT CHECK (papel IN ('a dmin','dev')))`,
		`CREATE TABLE usuarios (papel TEXT CHECK (papel IN ('admin','dev')) CHECK (0))`,
	} {
		if schemaChecks(reference) == schemaChecks(changed) {
			t.Fatalf("different constraints accepted: %s", changed)
		}
	}
	if got := schemaChecks(`CREATE TABLE x (value TEXT DEFAULT 'CHECK(0)') -- CHECK(0)`); got != "" {
		t.Fatalf("literal or comment interpreted as a CHECK: %q", got)
	}
}
