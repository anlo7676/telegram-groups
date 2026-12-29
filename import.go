package groups

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
)

type Legacy struct {
	Kind, Source, Title, Type, State, Phase, Action, Result, Delivery string
	Chat, UID, Manual, Stamp                                          int64
	Owned                                                             *int64
	Conflict                                                          bool
	Rules                                                             Rules
}

// The old importer already queued these outcomes. A closed task can have
// lost its note or been pruned, so never infer its absence from the job list.
func (v Legacy) coveredByOldImporter() bool {
	return v.Result == "queued" || v.Result == "working" || v.Result == "needs_admin" ||
		v.Delivery == "pending" || v.Delivery == "sending" || v.Delivery == "unknown"
}
func (v Legacy) needsReview(backfill bool) bool {
	if v.coveredByOldImporter() {
		return !backfill
	}
	return v.Result == "uncertain" || v.Result == "unknown" || v.Delivery == "uncertain"
}

func importLegacy(ctx context.Context, db *sql.DB, input io.Reader, commit bool) error {
	t, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer t.Rollback()
	sc := bufio.NewScanner(input)
	count, review, skip, backfilled := 0, 0, 0, 0
	for sc.Scan() {
		var v Legacy
		if json.Unmarshal(sc.Bytes(), &v) != nil || v.Source == "" {
			return fmt.Errorf("invalid input at row %d", count+skip+backfilled+1)
		}
		fingerprint := digest(string(sc.Bytes()))
		var old string
		var hasDelivery bool
		err = t.QueryRow(`SELECT summary->>'$.fingerprint', JSON_CONTAINS_PATH(summary,'one','$.delivery')
			FROM migration_map WHERE source_id=? FOR UPDATE`, v.Source).Scan(&old, &hasDelivery)
		backfill := err == nil
		if backfill {
			if old != fingerprint {
				return fmt.Errorf("source changed after import: %s", v.Source)
			}
			if v.Kind != "action" || hasDelivery {
				skip++
				continue
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		switch v.Kind {
		case "group":
			// The previous admin form accepted longer mutes. Preserve active deadlines
			// for manual reconciliation, cap future commands to the new seven-day policy.
			if v.Rules.Max > 10080 && v.Rules.Max <= 525600 && v.Rules.Default <= v.Rules.Max {
				slog.Warn("legacy mute limit capped", "chat", v.Chat, "minutes", v.Rules.Max)
				v.Rules.Max = 10080
				v.Rules.Default = min(v.Rules.Default, 10080)
			}
			if v.Type == "group" && (v.Rules.Mute || v.Rules.Verify) {
				return fmt.Errorf("unsupported basic group rules: %d", v.Chat)
			}
			if v.Chat >= 0 || !v.Rules.valid() || v.Rules.validateKeywords() != nil || (v.Type != "group" && v.Type != "supergroup") {
				return errConflict
			}
			if _, err = t.Exec("INSERT INTO bot_chats(chat,title,kind) VALUES(?,?,?) ON DUPLICATE KEY UPDATE kind=?", v.Chat, v.Title, v.Type, v.Type); err != nil {
				return err
			}
			if _, err = t.Exec("INSERT INTO managed_groups(chat,rules) VALUES(?,?)", v.Chat, encode(v.Rules)); err != nil {
				return err
			}
			if err = queue(t, Event{Chat: v.Chat, Kind: "menu"}, now()); err != nil {
				return err
			}
		case "directory":
			if _, err = t.Exec("INSERT IGNORE INTO bot_chats(chat,title,kind,state) VALUES(?,?,'unknown',?)", v.Chat, v.Title, v.State); err != nil {
				return err
			}
		case "member":
			if v.Chat >= 0 || v.UID <= 0 {
				return errConflict
			}
			var raw []byte
			if err = t.QueryRow("SELECT rules FROM managed_groups WHERE chat=?", v.Chat).Scan(&raw); err != nil {
				return err
			}
			var r Rules
			if err = json.Unmarshal(raw, &r); err != nil {
				return err
			}
			phase := v.Phase
			if phase == "cancelled" {
				phase = "none"
			}
			m := State{UID: v.UID, Chat: v.Chat, Phase: phase, Manual: v.Manual, Owned: -1, Stamp: v.Stamp, Policy: r}
			if v.Owned != nil {
				m.Owned = *v.Owned
			}
			switch phase {
			case "held", "pending":
				if r.Verify {
					m.Phase = "held"
					m.SID = randomID()
				} else {
					m.Phase = "none"
				}
			case "passed", "left", "kicked", "none":
			default:
				m.Phase = "review"
			}
			if v.Conflict || v.Manual > now() || m.Owned == 0 || m.Owned > now() {
				m.Phase = "review"
			}
			if m.Phase == "review" {
				m.ReviewFrom = phase
				review++
			}
			var n int
			if err = t.QueryRow("SELECT COUNT(*) FROM members WHERE chat=? AND uid=?", v.Chat, v.UID).Scan(&n); err != nil || n > 0 {
				return errConflict
			}
			if err = m.save(t); err != nil {
				return err
			}
		case "action":
			if v.needsReview(backfill) {
				var exists bool
				if backfill {
					if err := t.QueryRow(`SELECT EXISTS(SELECT 1 FROM scheduled_jobs
						WHERE chat=? AND uid=? AND kind='legacy' AND note=?)`, v.Chat, v.UID, v.Source).Scan(&exists); err != nil {
						return err
					}
				}
				if !exists {
					if _, err = t.Exec(`INSERT INTO scheduled_jobs(chat,uid,kind,payload,due,status,note,updated) VALUES(?,?,'legacy',JSON_OBJECT(),?,'review',?,?)`, v.Chat, v.UID, now(), v.Source, now()); err != nil {
						return err
					}
					review++
				}
			}
			if backfill {
				// Persist the one-time marker in the same transaction as the review.
				if _, err = t.Exec("UPDATE migration_map SET summary=JSON_SET(summary,'$.delivery',?) WHERE source_id=?", v.Delivery, v.Source); err != nil {
					return err
				}
				backfilled++
				continue
			}
		default:
			return errConflict
		}
		if _, err = t.Exec("INSERT INTO migration_map VALUES(?,?,?)", v.Source, now(), encode(Params{"fingerprint": fingerprint, "type": v.Kind, "chat": v.Chat, "uid": v.UID, "action": v.Action, "result": v.Result, "delivery": v.Delivery, "stamp": v.Stamp, "phase": v.Phase})); err != nil {
			return err
		}
		count++
	}
	if err = sc.Err(); err != nil {
		return err
	}
	if count+skip+backfilled == 0 {
		return errors.New("empty export")
	}
	outcome := "dry-run"
	if commit {
		if err = t.Commit(); err != nil {
			return fmt.Errorf("migration commit failed: %w", err)
		}
		outcome = "committed"
	} else if err = t.Rollback(); err != nil {
		return err
	}
	slog.Info("migration", "new", count, "backfilled", backfilled, "review", review, "unchanged", skip, "outcome", outcome)
	return nil
}
