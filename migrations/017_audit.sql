-- +goose Up
ALTER TABLE audit_logs ADD COLUMN batch_id CHAR(32) NULL, ADD COLUMN targets JSON NULL, ADD COLUMN details JSON NULL, ADD UNIQUE KEY audit_batch(batch_id);
ALTER TABLE scheduled_jobs ADD COLUMN batch_id CHAR(32) NULL, ADD INDEX job_batch(batch_id);
-- +goose Down
ALTER TABLE scheduled_jobs DROP INDEX job_batch,DROP COLUMN batch_id;
ALTER TABLE audit_logs DROP INDEX audit_batch,DROP COLUMN batch_id,DROP COLUMN targets,DROP COLUMN details;
