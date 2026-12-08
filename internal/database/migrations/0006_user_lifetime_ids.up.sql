-- Keep the user's identity stable even after the current highest ID is deleted.
-- This migration runs inside a transaction with foreign keys enabled. Dropping
-- the old parent invokes their DELETE actions, so save and restore each affected
-- child row or reference instead of trying to disable foreign keys mid-transaction.
CREATE TEMP TABLE usuarios_v5_sessoes AS SELECT * FROM sessoes;
CREATE TEMP TABLE usuarios_v5_chaves AS SELECT * FROM chaves_ssh;
CREATE TEMP TABLE usuarios_v5_notificacoes AS SELECT * FROM notificacoes;
CREATE TEMP TABLE usuarios_v5_execucoes AS SELECT id, usuario_id FROM execucoes WHERE usuario_id IS NOT NULL;
CREATE TEMP TABLE usuarios_v5_referencias AS SELECT projeto, condicao, definida_por FROM referencias WHERE definida_por IS NOT NULL;
CREATE TEMP TABLE usuarios_v5_relatos AS SELECT id, usuario_id FROM relatos WHERE usuario_id IS NOT NULL;
CREATE TEMP TABLE usuarios_v5_github AS SELECT id, usuario_id FROM integracao_github WHERE usuario_id IS NOT NULL;

CREATE TABLE usuarios_novo (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    login TEXT NOT NULL UNIQUE COLLATE NOCASE,
    nome TEXT NOT NULL,
    senha_hash TEXT NOT NULL,
    papel TEXT NOT NULL CHECK (papel IN ('admin','dev')),
    ativo INTEGER NOT NULL DEFAULT 1,
    criado_em TEXT NOT NULL,
    atualizado_em TEXT NOT NULL,
    pendente INTEGER NOT NULL DEFAULT 0,
    mantenedor INTEGER NOT NULL DEFAULT 0
);
INSERT INTO usuarios_novo(id,login,nome,senha_hash,papel,ativo,criado_em,atualizado_em,pendente,mantenedor)
    SELECT id,login,nome,senha_hash,papel,ativo,criado_em,atualizado_em,pendente,mantenedor FROM usuarios;

-- Also make the copy safe when applied with foreign keys disabled (schema validation).
DELETE FROM sessoes;
DELETE FROM chaves_ssh;
DELETE FROM notificacoes;
DROP TABLE usuarios;
ALTER TABLE usuarios_novo RENAME TO usuarios;

INSERT INTO sessoes SELECT * FROM usuarios_v5_sessoes;
INSERT INTO chaves_ssh SELECT * FROM usuarios_v5_chaves;
INSERT INTO notificacoes SELECT * FROM usuarios_v5_notificacoes;
UPDATE execucoes AS e SET usuario_id=v.usuario_id FROM usuarios_v5_execucoes AS v WHERE e.id=v.id;
UPDATE referencias AS r SET definida_por=v.definida_por FROM usuarios_v5_referencias AS v WHERE r.projeto=v.projeto AND r.condicao=v.condicao;
UPDATE relatos AS r SET usuario_id=v.usuario_id FROM usuarios_v5_relatos AS v WHERE r.id=v.id;
UPDATE integracao_github AS g SET usuario_id=v.usuario_id FROM usuarios_v5_github AS v WHERE g.id=v.id;

DROP TABLE usuarios_v5_sessoes;
DROP TABLE usuarios_v5_chaves;
DROP TABLE usuarios_v5_notificacoes;
DROP TABLE usuarios_v5_execucoes;
DROP TABLE usuarios_v5_referencias;
DROP TABLE usuarios_v5_relatos;
DROP TABLE usuarios_v5_github;

-- Legacy metadata can still contain IDs of deleted users after ON DELETE SET
-- NULL. Do not assign those IDs to new users. IDs with no surviving record are
-- unknowable; AUTOINCREMENT remembers every new high-water mark going forward.
INSERT INTO sqlite_sequence(name,seq) SELECT 'usuarios',0 WHERE NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name='usuarios');
WITH historical_ids(id) AS (
    SELECT CASE WHEN json_valid(dados) THEN json_extract(dados, '$.usuario_id') END FROM execucoes
    UNION ALL
    SELECT CASE WHEN json_valid(dados) THEN json_extract(dados, '$.usuario_id') END FROM envios
)
UPDATE sqlite_sequence
SET seq=max(seq, coalesce((SELECT max(id) FROM historical_ids WHERE typeof(id)='integer'),0))
WHERE name='usuarios';
