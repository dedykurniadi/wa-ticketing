-- +goose Up
-- Migration baseline (Fase 0): hanya untuk menguji runner.
-- Tabel chats/messages dibuat di Fase 1.
SELECT 1;

-- +goose Down
SELECT 1;
