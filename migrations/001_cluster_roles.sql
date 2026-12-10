-- WebLab #6 — кластерные роли Postgres (создаются один раз на кластер).
-- Роли не привязаны к БД: права выдаются в схемных миграциях каждой БД.
-- Файл без транзакции — выполняется psql в автокоммите.

-- Роль владельца бизнес-логики приложения (RLS-политики ссылаются на неё)
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = 'app_user') THEN
        CREATE ROLE app_user NOLOGIN;
    END IF;
END
$$;

-- Роль администратора приложения
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = 'app_admin') THEN
        CREATE ROLE app_admin NOLOGIN;
    END IF;
END
$$;

-- Роль только для чтения (read-инстансы сервисов)
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = 'reader') THEN
        CREATE ROLE reader LOGIN PASSWORD 'readpass';
    END IF;
END
$$;

-- Роль стриминговой репликации (pg_basebackup + wal sender)
DO $$
BEGIN
    IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = 'replicator') THEN
        CREATE ROLE replicator LOGIN REPLICATION PASSWORD 'secret';
    END IF;
END
$$;
