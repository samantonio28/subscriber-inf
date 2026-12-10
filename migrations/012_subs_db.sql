-- WebLab #6 — схема subs_db (владелец данных: subs-svc).
-- Таблицы: subscriptions, payments.
-- Межбазовые ссылки без FK (FK между БД невозможны):
--   subscriptions.user_id       → users_db.users      (проверяет users-svc при покупке)
--   subscriptions.plan_id       → catalog_db.subscription_plans (проверяет catalog-svc)
--   subscriptions.promocode_id  → catalog_db.promocodes         (проверяет catalog-svc)
--   payments.user_id            → users_db.users
-- Денормализация: subscriptions.service_name — снапшот имени сервиса на момент
-- покупки (ранее subscriptions JOIN services; теперь чтение без catalog_db).

\c subs_db

BEGIN;

CREATE TYPE subscription_type AS ENUM ('usual', 'promocode', 'family');
CREATE TYPE payment_type AS ENUM ('income', 'expence');

CREATE TABLE subscriptions (
    sub_id INTEGER GENERATED ALWAYS AS IDENTITY,
    user_id UUID NOT NULL,
    plan_id INTEGER NOT NULL,
    promocode_id INTEGER,
    price INTEGER NOT NULL,
    sub_type subscription_type DEFAULT 'usual',
    start_date DATE,
    end_date DATE,
    service_name VARCHAR NOT NULL
);

CREATE TABLE payments (
    paym_id INTEGER GENERATED ALWAYS AS IDENTITY,
    user_id UUID NOT NULL,
    card_number VARCHAR(30),
    amount INTEGER NOT NULL,
    paym_type payment_type
);

ALTER TABLE subscriptions ADD PRIMARY KEY (sub_id);
ALTER TABLE subscriptions ADD CONSTRAINT check_price_positive CHECK (price > 0);
ALTER TABLE subscriptions ADD CONSTRAINT valid_start_date
    CHECK (EXTRACT(DAY FROM start_date) = 1);
ALTER TABLE subscriptions ADD CONSTRAINT valid_end_date
    CHECK (end_date IS NULL OR (EXTRACT(DAY FROM end_date) = 1 AND end_date >= start_date));

ALTER TABLE payments ADD PRIMARY KEY (paym_id);
ALTER TABLE payments ADD CONSTRAINT check_amount_positive CHECK (amount > 0);
ALTER TABLE payments ADD CONSTRAINT valid_card_number
    CHECK (
        (paym_type = 'expence' AND card_number IS NULL) OR
        (paym_type = 'income' AND card_number IS NOT NULL)
    );

-- --- Гранты ---
GRANT USAGE ON SCHEMA public TO app_user, app_admin, reader;
GRANT SELECT ON subscriptions, payments TO app_user;
GRANT INSERT ON subscriptions, payments TO app_user;
GRANT DELETE ON subscriptions TO app_user;
GRANT ALL PRIVILEGES ON ALL TABLES IN SCHEMA public TO app_admin;
GRANT ALL PRIVILEGES ON ALL SEQUENCES IN SCHEMA public TO app_admin;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO reader;

-- --- Row Level Security ---
ALTER TABLE subscriptions ENABLE ROW LEVEL SECURITY;
ALTER TABLE payments ENABLE ROW LEVEL SECURITY;

CREATE POLICY subscription_select_own ON subscriptions FOR SELECT TO app_user
    USING (user_id = current_setting('app.current_user_id', TRUE)::UUID);
CREATE POLICY subscription_insert_own ON subscriptions FOR INSERT TO app_user
    WITH CHECK (user_id = current_setting('app.current_user_id', TRUE)::UUID);
CREATE POLICY subscription_delete_own ON subscriptions FOR DELETE TO app_user
    USING (user_id = current_setting('app.current_user_id', TRUE)::UUID);
CREATE POLICY payment_select_own ON payments FOR SELECT TO app_user
    USING (user_id = current_setting('app.current_user_id', TRUE)::UUID);
CREATE POLICY payment_insert_own ON payments FOR INSERT TO app_user
    WITH CHECK (user_id = current_setting('app.current_user_id', TRUE)::UUID);

CREATE POLICY admin_all_subscriptions ON subscriptions FOR ALL TO app_admin USING (true) WITH CHECK (true);
CREATE POLICY admin_all_payments ON payments FOR ALL TO app_admin USING (true) WITH CHECK (true);

CREATE POLICY reader_select_subscriptions ON subscriptions FOR SELECT TO reader USING (true);
CREATE POLICY reader_select_payments ON payments FOR SELECT TO reader USING (true);

COMMIT;
