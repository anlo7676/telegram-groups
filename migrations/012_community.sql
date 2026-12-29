-- +goose Up
CREATE TABLE applications (
 chat BIGINT NOT NULL, uid BIGINT NOT NULL, seq BIGINT NOT NULL, contact BIGINT NOT NULL, processing BIGINT NOT NULL DEFAULT 0,
 sid VARCHAR(40) NOT NULL, question VARCHAR(64) NOT NULL, prompt BIGINT NOT NULL DEFAULT 0,
 created BIGINT NOT NULL, deadline BIGINT NOT NULL, status VARCHAR(20) NOT NULL DEFAULT 'open',
 PRIMARY KEY(chat,uid), UNIQUE(sid), INDEX(uid,prompt), INDEX(status,deadline));
CREATE TABLE tickets (
 id BIGINT AUTO_INCREMENT PRIMARY KEY, chat BIGINT NOT NULL, uid BIGINT NOT NULL, actor BIGINT NOT NULL,
 kind VARCHAR(16) NOT NULL, msg BIGINT NOT NULL, detail VARCHAR(500) NOT NULL,
 status VARCHAR(24) NOT NULL DEFAULT 'open', created BIGINT NOT NULL, INDEX(chat,status,id),INDEX(chat,actor,created));
CREATE TABLE announcement_slots(chat BIGINT NOT NULL,slot BIGINT NOT NULL,PRIMARY KEY(chat,slot), INDEX(slot));
-- +goose Down
DROP TABLE announcement_slots,tickets,applications;
