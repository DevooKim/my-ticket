-- +goose Up
-- Sync by account (SPEC §7.1, §7.6, §6.4 0.2.0 step 10). Each change carries
-- one scope: a project, or an account. Who receives it is decided when it is
-- sent, from the project_members rows of that moment.
--
-- No index on these: a device reads the log forward from its cursor, and a
-- scan in seq order that skips other accounts' changes beats collecting one
-- account's changes through an index and sorting them (measured, MY-84).
ALTER TABLE changes ADD COLUMN project_id TEXT;
ALTER TABLE changes ADD COLUMN account_id TEXT;

-- Everything logged before belongs to the first account. Other accounts start
-- with a bootstrap and never need these changes.
UPDATE changes SET account_id = (SELECT actor_id FROM accounts WHERE admin);

-- +goose Down
ALTER TABLE changes DROP COLUMN account_id;
ALTER TABLE changes DROP COLUMN project_id;
