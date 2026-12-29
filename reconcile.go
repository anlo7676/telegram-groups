package groups

import (
	"context"
	"database/sql"
)

// Runs in the job transaction. Never retry a mutation with unknown delivery.
func reconcileFailure(t *sql.Tx, j Job) error {
	if j.Kind != "decision" && j.Kind != "answer" && j.Kind != "case_action" && j.Kind != "mod" && j.Kind != "penalty" {
		return nil
	}
	var unknown bool
	if err := t.QueryRow("SELECT EXISTS(SELECT 1 FROM moderation_actions WHERE job=? AND result='unknown')", j.ID).Scan(&unknown); err != nil {
		return err
	}
	if j.Kind == "mod" && j.Op == "purge" {
		msg := "清理失败，请检查权限和消息时限。"
		if unknown {
			msg = "批量删除结果不确定，请先在群内核对。"
		}
		return queue(t, Event{Kind: "plain", Chat: j.Chat, Arg: msg, Topic: j.Topic}, now())
	}
	switch j.Kind {
	case "decision", "answer":
		status := "manual"
		if unknown {
			status = "check"
		}
		_, err := t.Exec("UPDATE applications SET status=?,processing=0,prompt=0,question='' WHERE sid=? AND (processing=? OR (processing=0 AND status IN ('approve','decline')))", status, j.SID, j.ID)
		return err
	case "case_action":
		status := "failed"
		if unknown {
			status = "check"
		}
		if _, err := t.Exec("UPDATE tickets SET status=?,failure_reason=(SELECT LEFT(note,180) FROM scheduled_jobs WHERE id=?),completed_at=? WHERE job_id=? AND status='queued'", status, j.ID, now(), j.ID); err != nil {
			return err
		}
	}
	switch j.Op {
	case "ban", "kick", "black", "unban":
	default:
		return nil
	}
	if !unknown && j.Op != "black" {
		return nil
	}
	m, err := readState(context.Background(), t, j.Chat, j.UID)
	if err != nil {
		return err
	}
	if m.Phase == "review" || m.Stamp > j.Date || m.CommandDate > j.Date || j.Op == "black" && m.Seq != j.Seq {
		return nil
	}
	m.ReviewFrom = m.Phase
	m.Phase = "review"
	return m.save(t)
}
