-- +goose Up
ALTER TABLE managed_groups ADD COLUMN revision BIGINT NOT NULL DEFAULT 1;
ALTER TABLE member_checks ADD COLUMN last_attempt BIGINT NOT NULL DEFAULT 0, ADD COLUMN failures INT NOT NULL DEFAULT 0, ADD COLUMN next_check BIGINT NOT NULL DEFAULT 0;
CREATE TABLE review_monitor (id TINYINT PRIMARY KEY,amount BIGINT NOT NULL,last_id BIGINT NOT NULL,notified BIGINT NOT NULL);
CREATE TABLE purge_messages (chat BIGINT NOT NULL,uid BIGINT NOT NULL,msg BIGINT NOT NULL,stamp BIGINT NOT NULL,PRIMARY KEY(chat,uid,msg),INDEX(stamp));
-- +goose Down
DROP TABLE purge_messages,review_monitor;
ALTER TABLE member_checks DROP COLUMN next_check,DROP COLUMN failures,DROP COLUMN last_attempt;
ALTER TABLE managed_groups DROP COLUMN revision;
