-- +goose Up
ALTER TABLE applications DROP PRIMARY KEY, ADD PRIMARY KEY(chat,uid,seq),
 ADD COLUMN current_round TINYINT DEFAULT 1, ADD UNIQUE KEY one_current(chat,uid,current_round),
 ADD INDEX by_deadline(deadline);
UPDATE applications a LEFT JOIN scheduled_jobs j ON a.processing=j.id
 SET a.processing=0,a.status='check' WHERE a.processing<>0 AND (j.id IS NULL OR j.status IN ('review','done'));
UPDATE applications a SET status='check' WHERE status IN ('approve','decline') AND processing=0 AND NOT EXISTS (SELECT 1 FROM scheduled_jobs j WHERE j.chat=a.chat AND j.uid=a.uid AND j.kind='decision' AND j.status IN ('wait','running','sending') AND j.payload->>'$.SID'=a.sid);
ALTER TABLE tickets ADD COLUMN requested_action VARCHAR(20) NOT NULL DEFAULT '',
 ADD COLUMN job_id BIGINT NULL, ADD UNIQUE KEY by_job(job_id),
 ADD COLUMN completed_at BIGINT NOT NULL DEFAULT 0,
 ADD COLUMN failure_reason VARCHAR(180) NOT NULL DEFAULT '';
UPDATE tickets SET requested_action=status,status='check',failure_reason='旧版没有关联执行结果' WHERE status IN ('ban','mute','warn','delete');
-- +goose Down
ALTER TABLE tickets DROP INDEX by_job,DROP COLUMN requested_action,DROP COLUMN job_id,DROP COLUMN completed_at,DROP COLUMN failure_reason;
DELETE FROM applications WHERE current_round IS NULL;
ALTER TABLE applications DROP INDEX one_current,DROP INDEX by_deadline,DROP COLUMN current_round,DROP PRIMARY KEY,ADD PRIMARY KEY(chat,uid);
