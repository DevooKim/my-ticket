-- +goose Up
-- What a runner found on its machine: the models each ADE can run (a JSON
-- list of ade.Catalog) and when it looked. Synced like the rest of the row.
ALTER TABLE runners ADD COLUMN models TEXT NOT NULL DEFAULT '[]';
ALTER TABLE runners ADD COLUMN models_at TEXT;

-- +goose Down
ALTER TABLE runners DROP COLUMN models_at;
ALTER TABLE runners DROP COLUMN models;
