package groups

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const defaultSteps = "warn,10m,1h,1d,kick"

func (r Rules) validateActions() error {
	g := r.Guard
	if !g.enabled() && (g.FloodAction != "" || g.AI) {
		return errors.New("请先开启消息审核，可选仅记录作为基础策略")
	}
	if g.FloodAction != "" && g.Flood+g.Repeat+g.Media+g.Stickers+g.LinkLimit+g.Cross == 0 {
		return errors.New("请设置至少一个刷屏阈值")
	}
	if g.uses("steps") {
		steps := g.Steps
		if steps == "" {
			steps = defaultSteps
		}
		for _, step := range strings.Split(steps, ",") {
			switch step {
			case "warn", "kick", "ban":
				continue
			}
			if !r.Mute || duration(step, 0, r.Max) == 0 {
				return fmt.Errorf("阶梯 %s 需要开启禁言且时长不得超过群上限", step)
			}
		}
	}
	return nil
}
func sensitiveChange(a, b Rules) bool {
	return a.SelfUnmute != b.SelfUnmute || a.Guard != b.Guard || a.Community.Admission != b.Community.Admission || a.Community.LogChat != b.Community.LogChat || a.Community.Reports != b.Community.Reports
}

var errVersion = errors.New("群规则已变化，请重新加载后再保存")
var errSensitive = errors.New("请先核对并确认敏感规则变化")

func checkRevision(t *sql.Tx, chat int64, expected *int64, r Rules, confirmed, bulk bool) error {
	var revision int64
	var raw []byte
	err := t.QueryRow("SELECT revision,rules FROM managed_groups WHERE chat=? FOR UPDATE", chat).Scan(&revision, &raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if expected == nil || revision != *expected {
		return errVersion
	}
	old := defaults()
	if raw != nil {
		if e := json.Unmarshal(raw, &old); e != nil {
			return e
		}
	}
	if (sensitiveChange(old, r) || bulk) && !confirmed {
		return errSensitive
	}
	if bulk && old.Verify && !r.Verify {
		return errConflict
	}
	return nil
}
func failScan(t *sql.Tx, j Job) error {
	if j.Kind != "scan" {
		return nil
	}
	_, err := t.Exec(`INSERT INTO member_checks(chat,uid,username,live,reason,checked,last_attempt,failures,next_check)
VALUES(?,?,'','','巡检失败，等待重试',0,?,1,?)
ON DUPLICATE KEY UPDATE last_attempt=VALUES(last_attempt),reason=VALUES(reason),next_check=VALUES(last_attempt)+LEAST(86400,300*(1 << LEAST(9,failures+1))),failures=failures+1`, j.Chat, j.UID, now(), now()+300)
	if err != nil {
		return err
	}
	if j.Op == "auto" {
		_, err = t.Exec("UPDATE scheduled_jobs SET status='done',note='巡检失败，已记录退避',payload=JSON_OBJECT() WHERE id=? AND status='review'", j.ID)
	}
	return err
}

// Keep the last notified count and highest task ID across restarts.
func reviewAlert(t *sql.Tx) error {
	var n, latest, old, last, notified int64
	if err := t.QueryRow("SELECT COUNT(*),COALESCE(MAX(id),0) FROM scheduled_jobs WHERE status='review'").Scan(&n, &latest); err != nil {
		return err
	}
	if _, err := t.Exec("INSERT IGNORE INTO review_monitor VALUES(1,0,0,0)"); err != nil {
		return err
	}
	if err := t.QueryRow("SELECT amount,last_id,notified FROM review_monitor WHERE id=1 FOR UPDATE").Scan(&old, &last, &notified); err != nil {
		return err
	}
	msg := ""
	switch {
	case n == 0 && old > 0:
		msg = "复核任务已全部处理"
	case n >= old+10:
		msg = fmt.Sprintf("复核任务快速增加，当前 %d 条", n)
	case n > old || latest > last:
		msg = fmt.Sprintf("新增待复核任务，当前 %d 条", n)
	case n > 0 && now()-notified >= 86400:
		msg = fmt.Sprintf("每日汇总：待复核任务 %d 条", n)
	}
	if msg != "" {
		if err := notifyAlert(t, 0, msg); err != nil {
			return err
		}
		notified = now()
	}
	_, err := t.Exec("UPDATE review_monitor SET amount=?,last_id=?,notified=? WHERE id=1", n, latest, notified)
	return err
}
