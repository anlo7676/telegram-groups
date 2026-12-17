-- +goose Up
ALTER TABLE members
 ADD COLUMN review_from VARCHAR(24) NOT NULL DEFAULT '',
 ADD COLUMN command_date BIGINT NOT NULL DEFAULT 0,
 ADD COLUMN command_seq BIGINT NOT NULL DEFAULT 0;
ALTER TABLE verification_sessions ADD INDEX member_session(chat,uid,ended);
ALTER TABLE scheduled_jobs ADD INDEX member_events(chat,uid,kind,status);
CREATE TABLE verification_prompts (
 uid BIGINT NOT NULL, msg BIGINT NOT NULL, sid VARCHAR(48) NOT NULL,
 PRIMARY KEY(uid,msg), INDEX(sid)
);
INSERT INTO verification_prompts(uid,msg,sid)
 SELECT uid,prompt,sid FROM verification_sessions WHERE ended=0 AND prompt>0;
