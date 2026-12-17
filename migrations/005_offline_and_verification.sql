-- +goose Up
-- -1 means offline. After reactivation, ignore events through this Unix second.
ALTER TABLE managed_groups ADD COLUMN active_after BIGINT NOT NULL DEFAULT 0;
-- An operator can close the failed job before the verification timer fires.
ALTER TABLE verification_sessions ADD COLUMN submission_failed BOOLEAN NOT NULL DEFAULT FALSE;
