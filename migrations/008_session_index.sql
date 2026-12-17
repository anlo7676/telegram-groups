-- +goose Up
ALTER TABLE verification_sessions ADD INDEX group_sessions(chat,ended);
