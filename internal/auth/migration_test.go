package auth

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/bcosta19/lab-carga/internal/database"
)

func TestUserLifetimeIDsPreserveLegacyRelationships(t *testing.T) {
	root := t.TempDir()
	seedSchemaFive(t, root)
	b, err := database.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	latest, err := database.LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if err := database.ValidateSchema(t.Context(), b.DB, latest); err != nil {
		t.Fatalf("upgraded schema cannot be imported: %v", err)
	}
	for _, query := range []string{
		"SELECT count(*) FROM usuarios WHERE id=1 AND mantenedor=1",
		"SELECT count(*) FROM sessoes WHERE usuario_id=9 AND token_hash='sessao'",
		"SELECT count(*) FROM chaves_ssh WHERE usuario_id=9 AND impressao='sha'",
		"SELECT count(*) FROM notificacoes WHERE usuario_id=9 AND titulo='aviso'",
		"SELECT count(*) FROM execucoes WHERE usuario_id=9 AND id='ativa'",
		"SELECT count(*) FROM relatorios WHERE execucao='ativa'",
		"SELECT count(*) FROM referencias WHERE definida_por=9 AND execucao='ativa'",
		"SELECT count(*) FROM relatos WHERE usuario_id=9 AND titulo='relato'",
		"SELECT count(*) FROM integracao_github WHERE usuario_id=9 AND client_id='client'",
	} {
		var n int
		if err := b.DB.QueryRow(query).Scan(&n); err != nil || n != 1 {
			t.Fatalf("migration did not preserve data (%s): %d %v", query, n, err)
		}
	}

	s := New(b.DB)
	u := createTestUser(t, s, "primeira", "dev")
	if u.ID <= 60 {
		t.Fatalf("new ID %d overlaps legacy user history", u.ID)
	}
	if err := s.DeleteUser(u.ID); err != nil {
		t.Fatal(err)
	}
	if err := New(b.DB).RequestAccess("segunda", "Segunda", "senha segura"); err != nil {
		t.Fatal(err)
	}
	next, err := s.UserByLogin("segunda")
	if err != nil || next.ID <= u.ID {
		t.Fatalf("deleted highest ID %d reused: %+v %v", u.ID, next, err)
	}

	if err := s.DeleteUser(9); err != nil {
		t.Fatal(err)
	}
	var cascaded, detached int
	if err := b.DB.QueryRow(`SELECT
		(SELECT count(*) FROM sessoes)+(SELECT count(*) FROM chaves_ssh)+(SELECT count(*) FROM notificacoes),
		(SELECT count(*) FROM execucoes WHERE id='ativa' AND usuario_id IS NULL)+
		(SELECT count(*) FROM referencias WHERE definida_por IS NULL)+
		(SELECT count(*) FROM relatos WHERE usuario_id IS NULL)+
		(SELECT count(*) FROM integracao_github WHERE usuario_id IS NULL)`).Scan(&cascaded, &detached); err != nil || cascaded != 0 || detached != 4 {
		t.Fatalf("DELETE actions changed: %d child rows left, %d detached: %v", cascaded, detached, err)
	}
	var invalid int
	if err := b.DB.QueryRow("SELECT count(*) FROM pragma_foreign_key_check").Scan(&invalid); err != nil || invalid != 0 {
		t.Fatalf("invalid foreign keys: %d %v", invalid, err)
	}
}

func seedSchemaFive(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "dados")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(dir, "lab.db")}
	db, err := sql.Open("sqlite", u.String()+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, name := range []string{
		"0001_initial.up.sql", "0002_access_requests.up.sql", "0003_reports.up.sql",
		"0004_maintainers_github.up.sql", "0005_notifications.up.sql",
	} {
		script, err := os.ReadFile(filepath.Join("..", "database", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(string(script)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`
		PRAGMA user_version=5;
		INSERT INTO usuarios(id,login,nome,senha_hash,papel,criado_em,atualizado_em,mantenedor)
			VALUES(1,'admin','Admin','x','admin','','',1),(9,'dev','Dev','x','dev','','',0),(60,'anterior','Anterior','x','dev','','',0);
		INSERT INTO envios(id,dados,criado_em) VALUES('envio','{"usuario_id":60}','');
		INSERT INTO execucoes(id,envio,usuario_id,status,dados,criada_em)
			VALUES('ativa','envio',9,'ok','{"usuario_id":9}','');
		INSERT INTO sessoes(token_hash,usuario_id,criada_em,expira_em,ultimo_uso) VALUES('sessao',9,'','','');
		INSERT INTO chaves_ssh(usuario_id,nome,chave,impressao,criada_em) VALUES(9,'note','chave','sha','');
		INSERT INTO notificacoes(usuario_id,tipo,titulo,criada_em) VALUES(9,'run','aviso','');
		INSERT INTO relatorios(execucao,dados) VALUES('ativa','{}');
		INSERT INTO referencias(projeto,condicao,execucao,definida_por,definida_em) VALUES('p','c','ativa',9,'');
		INSERT INTO relatos(usuario_id,autor,tipo,titulo,descricao,criado_em) VALUES(9,'Dev','duvida','relato','','');
		INSERT INTO integracao_github(id,usuario_id,client_id,repositorio,login_github,token,expira_em,refresh_token,refresh_expira_em,atualizado_em)
			VALUES(1,9,'client','','','','','','','');
		DELETE FROM usuarios WHERE id=60;
	`); err != nil {
		t.Fatal(err)
	}
}
