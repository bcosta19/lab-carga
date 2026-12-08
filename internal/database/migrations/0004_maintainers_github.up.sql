ALTER TABLE usuarios ADD COLUMN mantenedor INTEGER NOT NULL DEFAULT 0;
-- Someone has to connect GitHub: the first admin (who set up the lab) starts as maintainer.
UPDATE usuarios SET mantenedor=1 WHERE id=(SELECT min(id) FROM usuarios WHERE papel='admin' AND ativo=1);
-- Single row: the GitHub connection made by a maintainer in the panel (GitHub App device flow).
CREATE TABLE integracao_github (id INTEGER PRIMARY KEY CHECK (id=1), usuario_id INTEGER REFERENCES usuarios(id) ON DELETE SET NULL, client_id TEXT NOT NULL, repositorio TEXT NOT NULL, login_github TEXT NOT NULL, token TEXT NOT NULL, expira_em TEXT NOT NULL, refresh_token TEXT NOT NULL, refresh_expira_em TEXT NOT NULL, erro TEXT NOT NULL DEFAULT '', atualizado_em TEXT NOT NULL);
