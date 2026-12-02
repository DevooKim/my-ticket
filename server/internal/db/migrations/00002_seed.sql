-- +goose Up
INSERT INTO actors (id, kind, name) VALUES
    ('01938240-6c00-7000-8000-000000000001', 'human', '나'),
    ('01938240-6c00-7000-8000-000000000002', 'bot', 'claude-opus');

INSERT INTO bots (actor_id, ade, model, role, scope) VALUES
    ('01938240-6c00-7000-8000-000000000002', 'claude', 'opus', 'worker', 'commit');

INSERT INTO settings (key, value) VALUES ('max_running', '2');

-- +goose Down
DELETE FROM settings WHERE key = 'max_running';
DELETE FROM bots WHERE actor_id = '01938240-6c00-7000-8000-000000000002';
DELETE FROM actors WHERE id IN (
    '01938240-6c00-7000-8000-000000000001',
    '01938240-6c00-7000-8000-000000000002'
);
