CREATE TABLE notificacoes (id INTEGER PRIMARY KEY, usuario_id INTEGER NOT NULL REFERENCES usuarios(id) ON DELETE CASCADE, tipo TEXT NOT NULL, titulo TEXT NOT NULL, link TEXT NOT NULL DEFAULT '', criada_em TEXT NOT NULL, lida_em TEXT);
CREATE INDEX notificacoes_usuario ON notificacoes(usuario_id, lida_em, id);
-- GitHub state already seen for each report issue, to notify the author only about changes.
ALTER TABLE relatos ADD COLUMN issue_estado TEXT NOT NULL DEFAULT 'open';
ALTER TABLE relatos ADD COLUMN issue_comentarios INTEGER NOT NULL DEFAULT 0;
