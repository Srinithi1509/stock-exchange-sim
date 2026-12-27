-- Runs ONCE, the first time the Postgres container starts with an empty volume.
-- Creates a second database used only by integration tests,
-- so tests can wipe their data without touching your dev data.
CREATE DATABASE exchange_test;
