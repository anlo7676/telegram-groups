-- +goose Up
CREATE TABLE guard_hits (
 job BIGINT NOT NULL, chat BIGINT NOT NULL, msg BIGINT NOT NULL, uid BIGINT NOT NULL, reason VARCHAR(96) NOT NULL,
 decision VARCHAR(32) NOT NULL, created BIGINT NOT NULL, PRIMARY KEY(chat,msg), INDEX(created), INDEX(chat,uid,created));
CREATE TABLE traffic (
 chat BIGINT NOT NULL, msg BIGINT NOT NULL, uid BIGINT NOT NULL, topic BIGINT NOT NULL, stamp BIGINT NOT NULL,
 fingerprint CHAR(64) NOT NULL, media VARCHAR(16) NOT NULL, link BOOLEAN NOT NULL,
 PRIMARY KEY(chat,msg), INDEX(chat,uid,stamp), INDEX(chat,fingerprint,stamp), INDEX(stamp));
CREATE TABLE reply_limits(chat BIGINT NOT NULL,uid BIGINT NOT NULL,rule_id CHAR(64) NOT NULL,stamp BIGINT NOT NULL,PRIMARY KEY(chat,uid,rule_id),INDEX(stamp));
CREATE TABLE member_checks(chat BIGINT NOT NULL,uid BIGINT NOT NULL, username VARCHAR(128) NOT NULL, live VARCHAR(32) NOT NULL, reason VARCHAR(200) NOT NULL, checked BIGINT NOT NULL,PRIMARY KEY(chat,uid),INDEX(checked));
-- +goose Down
DROP TABLE member_checks,reply_limits,traffic,guard_hits;
