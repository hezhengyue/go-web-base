-- +goose Up
-- +goose StatementBegin
CREATE TABLE external_devices (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL,
    created_at INTEGER NOT NULL
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE external_devices;
-- +goose StatementEnd