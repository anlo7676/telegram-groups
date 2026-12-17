-- +goose Up
ALTER TABLE scheduled_jobs
 ADD COLUMN target_chat BIGINT GENERATED ALWAYS AS (CASE WHEN kind='migrate' THEN CAST(payload->>'$.Other' AS SIGNED) END) VIRTUAL,
 ADD COLUMN needs_review TINYINT GENERATED ALWAYS AS (status='review') VIRTUAL,
 ADD INDEX migration_target(target_chat,status,id),
 ADD INDEX job_list(needs_review,id),
 ADD INDEX submissions(uid,status,kind,chat);
