-- All money columns are BIGINT paise (₹1 = 100 paise). Never use floats for money.
-- CHECK constraints are a second safety net: even if the Go code has a bug,
-- PostgreSQL refuses to store a negative balance or holding.

CREATE TABLE users (
    id            BIGSERIAL PRIMARY KEY,
    email         TEXT        NOT NULL UNIQUE,
    password_hash TEXT        NOT NULL,
    name          TEXT        NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One cash account per user.
CREATE TABLE accounts (
    user_id         BIGINT      PRIMARY KEY REFERENCES users (id),
    available_paise BIGINT      NOT NULL CHECK (available_paise >= 0),
    blocked_paise   BIGINT      NOT NULL DEFAULT 0 CHECK (blocked_paise >= 0),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE symbols (
    symbol                TEXT    PRIMARY KEY,
    name                  TEXT    NOT NULL,
    tick_size_paise       BIGINT  NOT NULL DEFAULT 5 CHECK (tick_size_paise > 0),
    reference_price_paise BIGINT  NOT NULL CHECK (reference_price_paise > 0),
    is_active             BOOLEAN NOT NULL DEFAULT TRUE
);

-- Shares each user owns, per symbol.
CREATE TABLE holdings (
    user_id         BIGINT NOT NULL REFERENCES users (id),
    symbol          TEXT   NOT NULL REFERENCES symbols (symbol),
    available_qty   BIGINT NOT NULL DEFAULT 0 CHECK (available_qty >= 0),
    blocked_qty     BIGINT NOT NULL DEFAULT 0 CHECK (blocked_qty >= 0),
    avg_price_paise BIGINT NOT NULL DEFAULT 0 CHECK (avg_price_paise >= 0),
    PRIMARY KEY (user_id, symbol)
);

CREATE TABLE orders (
    id            BIGSERIAL PRIMARY KEY,
    user_id       BIGINT      NOT NULL REFERENCES users (id),
    symbol        TEXT        NOT NULL REFERENCES symbols (symbol),
    side          TEXT        NOT NULL CHECK (side IN ('BUY', 'SELL')),
    type          TEXT        NOT NULL CHECK (type IN ('LIMIT', 'MARKET')),
    price_paise   BIGINT      NOT NULL CHECK (price_paise > 0), -- limit or protection price
    quantity      BIGINT      NOT NULL CHECK (quantity > 0),
    filled_qty    BIGINT      NOT NULL DEFAULT 0 CHECK (filled_qty >= 0 AND filled_qty <= quantity),
    status        TEXT        NOT NULL CHECK (status IN ('OPEN', 'PARTIALLY_FILLED', 'FILLED', 'CANCELLED', 'REJECTED')),
    blocked_paise BIGINT      NOT NULL DEFAULT 0 CHECK (blocked_paise >= 0), -- money still blocked (BUY only)
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX orders_user_created_idx ON orders (user_id, created_at DESC);
CREATE INDEX orders_symbol_status_idx ON orders (symbol, status);

-- Filled by the ledger in Phase 3.
CREATE TABLE trades (
    id            BIGSERIAL PRIMARY KEY,
    symbol        TEXT        NOT NULL REFERENCES symbols (symbol),
    price_paise   BIGINT      NOT NULL CHECK (price_paise > 0),
    quantity      BIGINT      NOT NULL CHECK (quantity > 0),
    buy_order_id  BIGINT      NOT NULL REFERENCES orders (id),
    sell_order_id BIGINT      NOT NULL REFERENCES orders (id),
    buyer_id      BIGINT      NOT NULL REFERENCES users (id),
    seller_id     BIGINT      NOT NULL REFERENCES users (id),
    executed_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX trades_buyer_idx ON trades (buyer_id, executed_at DESC);
CREATE INDEX trades_seller_idx ON trades (seller_id, executed_at DESC);

-- Ledger idempotency (Phase 3): an event ID is stored once, so replays are skipped.
CREATE TABLE processed_events (
    event_id     TEXT        PRIMARY KEY,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
