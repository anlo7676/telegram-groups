-- +goose Up
CREATE TABLE daily_metrics (
 day_id INT NOT NULL, event_type VARCHAR(32) NOT NULL, amount BIGINT NOT NULL DEFAULT 0,
 PRIMARY KEY(day_id,event_type)
);
