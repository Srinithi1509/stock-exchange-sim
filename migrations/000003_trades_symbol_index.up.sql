-- Phase 4: the price chart asks for "the latest trades of one symbol".
-- This index finds them directly instead of reading the whole trades table.
CREATE INDEX trades_symbol_idx ON trades (symbol, executed_at DESC);
