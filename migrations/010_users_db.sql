-- WebLab #6 — схема users_db (владелец данных: users-svc).
-- Таблицы: users, user_referrals, cards, user_services.
-- Межбазовые FK нет: user_services.service_id — «мягкая» ссылка на catalog_db
-- (валидация service_id выполняется catalog-svc на уровне приложения).

\c users_db

BEGIN;

CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

CREATE TYPE user_role AS ENUM ('user', 'admin', 'analyst');

CREATE TABLE users (
    user_id UUID,
    email VARCHAR,
    password VARCHAR(30),
    user_name VARCHAR(20),
    age INTEGER,
    balance INTEGER,
    referral_code VARCHAR(20),
    role user_role NOT NULL DEFAULT 'user'
);

ALTER TABLE users ADD PRIMARY KEY (user_id);
ALTER TABLE users ADD CONSTRAINT unique_email UNIQUE (email);
ALTER TABLE users ADD CONSTRAINT check_age_adult CHECK (age >= 18);
ALTER TABLE users ADD CONSTRAINT check_balance_non_negative CHECK (balance >= 0);

CREATE TABLE user_referrals (
    referrer_id UUID NOT NULL,    -- кто пригласил
    referred_id UUID NOT NULL,    -- кого пригласили
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,

    PRIMARY KEY (referred_id),
    FOREIGN KEY (referrer_id) REFERENCES users(user_id),
    FOREIGN KEY (referred_id) REFERENCES users(user_id),
    CONSTRAINT no_self_referral CHECK (referrer_id != referred_id)
);

CREATE TABLE cards (
    user_id UUID,
    card_number VARCHAR(30)
);

-- Избранное (только v1 API): связка пользователя с сервисом.
-- service_id — мягкая ссылка на services из catalog_db (FK невозможен между БД).
CREATE TABLE user_services (
    user_id UUID NOT NULL,
    service_id INTEGER NOT NULL,
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,

    PRIMARY KEY (user_id, service_id)
);

ALTER TABLE cards ADD PRIMARY KEY (card_number);
ALTER TABLE cards ADD CONSTRAINT fk_cards_user FOREIGN KEY (user_id) REFERENCES users(user_id);

ALTER TABLE user_services ADD CONSTRAINT fk_user_services_user
    FOREIGN KEY (user_id) REFERENCES users(user_id) ON DELETE CASCADE;

-- --- Гранты ---
GRANT USAGE ON SCHEMA public TO app_user, app_admin, reader;
GRANT SELECT ON users, user_referrals, cards, user_services TO app_user;
GRANT INSERT, UPDATE, DELETE ON cards TO app_user;
GRANT ALL PRIVILEGES ON ALL TABLES IN SCHEMA public TO app_admin;
GRANT ALL PRIVILEGES ON ALL SEQUENCES IN SCHEMA public TO app_admin;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO reader;

-- --- Row Level Security ---
ALTER TABLE users ENABLE ROW LEVEL SECURITY;
ALTER TABLE cards ENABLE ROW LEVEL SECURITY;

-- Пользователь видит и меняет только свои данные (app.current_user_id ставит users-svc)
CREATE POLICY user_select_own ON users FOR SELECT TO app_user
    USING (user_id = current_setting('app.current_user_id', TRUE)::UUID);
CREATE POLICY card_all_own ON cards FOR ALL TO app_user
    USING (user_id = current_setting('app.current_user_id', TRUE)::UUID)
    WITH CHECK (user_id = current_setting('app.current_user_id', TRUE)::UUID);

-- Администратор — все строки
CREATE POLICY admin_all_users ON users FOR ALL TO app_admin USING (true) WITH CHECK (true);
CREATE POLICY admin_all_cards ON cards FOR ALL TO app_admin USING (true) WITH CHECK (true);

-- Read-only роль читает все строки
CREATE POLICY reader_select_users ON users FOR SELECT TO reader USING (true);
CREATE POLICY reader_select_cards ON cards FOR SELECT TO reader USING (true);

COMMIT;
