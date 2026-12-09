-- +goose Up
-- Instructions for the agents of a project, written by its owner and told to every bot that works in it (MY-109).
-- Devices that lack the column read the project's instructions as empty until they take the row again.
ALTER TABLE projects ADD COLUMN instructions TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE projects DROP COLUMN instructions;
