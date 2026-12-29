-- +goose Up
CREATE TABLE chat_moves(old_chat BIGINT PRIMARY KEY,new_chat BIGINT NOT NULL UNIQUE,moved BIGINT NOT NULL);
CREATE TABLE announcement_progress(chat BIGINT PRIMARY KEY,signature CHAR(64) NOT NULL,last_slot BIGINT NOT NULL);
ALTER TABLE scheduled_jobs ADD archived_at BIGINT NOT NULL DEFAULT 0;
CREATE TABLE activity_days(chat BIGINT NOT NULL,day_id INT NOT NULL,messages BIGINT NOT NULL,active_users BIGINT NOT NULL,joins BIGINT NOT NULL,departures BIGINT NOT NULL,passes BIGINT NOT NULL,PRIMARY KEY(chat,day_id),INDEX(day_id,chat));
INSERT INTO activity_days SELECT chat,day_id,SUM(messages),SUM(messages>0),SUM(joins),SUM(departures),SUM(passes) FROM activity GROUP BY chat,day_id;
CREATE TABLE violation_days(chat BIGINT NOT NULL,day_id INT NOT NULL,reason VARCHAR(96) NOT NULL,amount BIGINT NOT NULL,PRIMARY KEY(chat,day_id,reason),INDEX(day_id,chat));
INSERT INTO violation_days SELECT chat,FLOOR((created+28800)/86400),reason,COUNT(*) FROM guard_hits GROUP BY chat,FLOOR((created+28800)/86400),reason;
-- +goose Down
DROP TABLE chat_moves,announcement_progress,activity_days,violation_days;
ALTER TABLE scheduled_jobs DROP COLUMN archived_at;
