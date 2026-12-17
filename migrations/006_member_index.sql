-- +goose Up
ALTER TABLE members
 ADD COLUMN revision BIGINT NOT NULL DEFAULT 1,
 ADD COLUMN needs_review TINYINT GENERATED ALWAYS AS (phase='review') VIRTUAL,
 ADD INDEX member_list(needs_review,stamp,chat,uid),
 ADD INDEX group_pending(chat,phase),
 ADD INDEX manual_expiry(manual_until);
