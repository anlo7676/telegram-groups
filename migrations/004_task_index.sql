-- +goose Up
ALTER TABLE scheduled_jobs ADD INDEX job_kind_status(kind,status,id);
