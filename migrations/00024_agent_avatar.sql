-- +goose Up
ALTER TABLE agents ADD COLUMN IF NOT EXISTS avatar_url TEXT NOT NULL DEFAULT '';

-- Berikan avatar default deterministik untuk agen yang sudah ada
UPDATE agents SET avatar_url = '/avatars/lion.svg' WHERE lower(username) = 'admin' AND avatar_url = '';
UPDATE agents SET avatar_url = '/avatars/tiger.svg' WHERE lower(username) = 'superadmin' AND avatar_url = '';
UPDATE agents SET avatar_url = '/avatars/fox.svg' WHERE lower(username) = 'budi' AND avatar_url = '';
UPDATE agents SET avatar_url = '/avatars/cat.svg' WHERE lower(username) = 'rina' AND avatar_url = '';
UPDATE agents SET avatar_url = '/avatars/panda.svg' WHERE lower(username) = 'bowo' AND avatar_url = '';

-- +goose Down
ALTER TABLE agents DROP COLUMN avatar_url;
