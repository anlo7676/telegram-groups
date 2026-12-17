-- name: GroupRules :one
SELECT g.rules, c.kind, g.active_after FROM managed_groups g JOIN bot_chats c ON c.chat=g.chat WHERE g.chat=?;
-- name: GetCursor :one
SELECT next_id FROM polling_state WHERE bot=?;
-- name: GetSession :one
SELECT username, csrf FROM admin_sessions WHERE digest=? AND expires>UNIX_TIMESTAMP();
-- name: Logout :exec
DELETE FROM admin_sessions WHERE digest=?;
