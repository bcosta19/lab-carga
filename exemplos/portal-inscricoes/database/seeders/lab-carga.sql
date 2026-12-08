-- Exemplo genérico de massa sintética para testes de carga em MySQL/MariaDB.
-- Adapte nomes de tabelas e colunas ao esquema real da sua aplicação Laravel.

SET FOREIGN_KEY_CHECKS = 0;

CREATE TEMPORARY TABLE IF NOT EXISTS _seq (n INT PRIMARY KEY);
TRUNCATE TABLE _seq;

INSERT INTO _seq (n)
WITH RECURSIVE seq(n) AS (
    SELECT 1
    UNION ALL
    SELECT n + 1 FROM seq WHERE n < GREATEST(@n_users, @n_insc)
)
SELECT n FROM seq;

INSERT INTO users (id, name, email, cpf, password, created_at, updated_at)
SELECT
    n,
    CONCAT('Participante ', n),
    CONCAT('participante', n, '@exemplo.test'),
    CONCAT(LPAD(100000000 + n, 9, '0'), '00'),
    @hash,
    NOW() - INTERVAL (n % 180) DAY,
    NOW()
FROM _seq
WHERE n <= @n_users;

INSERT INTO inscricoes (id, user_id, ciclo_id, status, created_at, updated_at)
SELECT
    n,
    ((n - 1) % FLOOR(@n_users / 2)) + 1,
    1,
    CASE WHEN n % 5 = 0 THEN 'aprovada' ELSE 'em_analise' END,
    NOW() - INTERVAL (n % 90) DAY,
    NOW()
FROM _seq
WHERE n <= @n_insc;

DROP TEMPORARY TABLE IF EXISTS _seq;
SET FOREIGN_KEY_CHECKS = 1;

ANALYZE TABLE users, inscricoes;
