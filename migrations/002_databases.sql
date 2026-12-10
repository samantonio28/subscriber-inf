-- WebLab #6 — разделение данных по базам (по границам сервисов):
--   users_db   — users, user_referrals, cards, user_services (сервис users-svc)
--   catalog_db — services, subscription_plans, promocodes (сервис catalog-svc)
--   subs_db    — subscriptions, payments (сервис subs-svc)
-- CREATE DATABASE нельзя выполнять внутри транзакции — файл без BEGIN/COMMIT.

CREATE DATABASE users_db;
CREATE DATABASE catalog_db;
CREATE DATABASE subs_db;

-- Доступ к новым БД для ролей приложения и read-only роли
GRANT CONNECT ON DATABASE users_db TO app_user, app_admin, reader;
GRANT CONNECT ON DATABASE catalog_db TO app_user, app_admin, reader;
GRANT CONNECT ON DATABASE subs_db TO app_user, app_admin, reader;
