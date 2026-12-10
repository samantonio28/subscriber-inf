-- WebLab #6 — схема catalog_db (владелец данных: catalog-svc).
-- Таблицы: services, subscription_plans, promocodes.
-- promocodes.sub_id: колонка сохранена (nullable) как legacy, FK на subscriptions
-- (subs_db) не создаётся — межбазовая ссылка невозможна.

\c catalog_db

BEGIN;

CREATE TYPE promocode_status AS ENUM ('ACTIVE', 'USED', 'DISABLED');

CREATE TABLE services (
    service_id INTEGER GENERATED ALWAYS AS IDENTITY,
    service_name VARCHAR,
    sub_duration_id_default INTEGER DEFAULT 1,
    users_count INTEGER DEFAULT 1,
    has_promocodes BOOLEAN DEFAULT FALSE
);

ALTER TABLE services ADD PRIMARY KEY (service_id);
ALTER TABLE services ADD CONSTRAINT unique_service_name UNIQUE (service_name);
ALTER TABLE services ADD CONSTRAINT nn_service_name CHECK (service_name IS NOT NULL);

CREATE TABLE subscription_plans (
    plan_id INTEGER GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    service_id INTEGER NOT NULL REFERENCES services(service_id),
    duration_days INTEGER NOT NULL CHECK (duration_days > 0),
    name VARCHAR(255) NOT NULL,
    price INTEGER NOT NULL CHECK (price > 0),
    UNIQUE (service_id, duration_days, price)
);

CREATE TABLE promocodes (
    promocode_id INTEGER GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    service_id INTEGER NOT NULL REFERENCES services(service_id),
    promocode VARCHAR(10),
    sub_id INTEGER,                    -- legacy, без FK (subs_db в другой базе)
    plan_id INTEGER REFERENCES subscription_plans(plan_id),
    created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    discount INTEGER NOT NULL DEFAULT 0,
    max_uses INTEGER NOT NULL DEFAULT 1,
    cur_uses INTEGER NOT NULL DEFAULT 0,
    status promocode_status NOT NULL DEFAULT 'ACTIVE',
    duration_days INTEGER NOT NULL DEFAULT 3,
    expires_at TIMESTAMP
);

ALTER TABLE promocodes ADD CONSTRAINT nn_promocode CHECK (promocode IS NOT NULL);
ALTER TABLE promocodes ADD CONSTRAINT discount_range CHECK (discount >= 0 AND discount <= 100);
ALTER TABLE promocodes ADD CONSTRAINT uses_check CHECK (cur_uses <= max_uses AND cur_uses >= 0);

-- --- Гранты ---
GRANT USAGE ON SCHEMA public TO app_user, app_admin, reader;
GRANT SELECT ON services, subscription_plans, promocodes TO app_user;
GRANT ALL PRIVILEGES ON ALL TABLES IN SCHEMA public TO app_admin;
GRANT ALL PRIVILEGES ON ALL SEQUENCES IN SCHEMA public TO app_admin;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO reader;

COMMIT;
