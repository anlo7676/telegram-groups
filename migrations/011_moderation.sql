-- +goose Up
CREATE TABLE access_list(chat BIGINT NOT NULL,uid BIGINT NOT NULL,policy VARCHAR(20) NOT NULL,reason VARCHAR(180) NOT NULL,expires BIGINT NOT NULL,PRIMARY KEY(chat,uid),INDEX(expires));
CREATE TABLE warnings(job BIGINT PRIMARY KEY,chat BIGINT NOT NULL,uid BIGINT NOT NULL,actor BIGINT NOT NULL,reason VARCHAR(100) NOT NULL,created BIGINT NOT NULL,expires BIGINT NOT NULL,revoked BOOLEAN NOT NULL DEFAULT FALSE,INDEX(chat,uid,revoked,expires),INDEX(created));
CREATE TABLE arrivals(chat BIGINT NOT NULL,seq BIGINT NOT NULL,uid BIGINT NOT NULL,stamp BIGINT NOT NULL,PRIMARY KEY(chat,seq),INDEX(chat,stamp),INDEX(stamp));
CREATE TABLE raids(chat BIGINT PRIMARY KEY,level_no INT NOT NULL,expires BIGINT NOT NULL);
-- +goose Down
DROP TABLE raids,arrivals,warnings,access_list;
