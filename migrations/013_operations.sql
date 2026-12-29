-- +goose Up
ALTER TABLE admin_users ADD COLUMN access_role VARCHAR(16) NOT NULL DEFAULT 'owner', ADD COLUMN scope_ids JSON NULL;
ALTER TABLE admin_users ALTER COLUMN access_role SET DEFAULT 'viewer';
ALTER TABLE tickets ADD COLUMN notice BIGINT NOT NULL DEFAULT 0, ADD COLUMN notified_chat BIGINT NOT NULL DEFAULT 0;
CREATE TABLE member_profiles(chat BIGINT NOT NULL,uid BIGINT NOT NULL,joined_at BIGINT NOT NULL DEFAULT 0,verified_at BIGINT NOT NULL DEFAULT 0,handle VARCHAR(128) NOT NULL DEFAULT '',PRIMARY KEY(chat,uid));
CREATE TABLE rule_history(id BIGINT AUTO_INCREMENT PRIMARY KEY,chat BIGINT NOT NULL,username VARCHAR(64) NOT NULL,rules JSON NOT NULL,created BIGINT NOT NULL,INDEX(chat,id),INDEX(created));
CREATE TABLE activity(chat BIGINT NOT NULL,day_id INT NOT NULL,uid BIGINT NOT NULL,messages INT NOT NULL DEFAULT 0,joins INT NOT NULL DEFAULT 0,departures INT NOT NULL DEFAULT 0,passes INT NOT NULL DEFAULT 0,PRIMARY KEY(chat,day_id,uid),INDEX(day_id,messages));
CREATE TABLE invitations(chat BIGINT NOT NULL,day_id INT NOT NULL,source VARCHAR(100) NOT NULL,joins INT NOT NULL,PRIMARY KEY(chat,day_id,source),INDEX(day_id));
CREATE TABLE alerts(id BIGINT AUTO_INCREMENT PRIMARY KEY, chat BIGINT NOT NULL, reason VARCHAR(200) NOT NULL, created BIGINT NOT NULL,INDEX(chat,created), INDEX(created));
-- +goose Down
ALTER TABLE tickets DROP COLUMN notice,DROP COLUMN notified_chat;
DROP TABLE member_profiles,alerts,invitations,activity,rule_history;
ALTER TABLE admin_users DROP COLUMN access_role, DROP COLUMN scope_ids;
