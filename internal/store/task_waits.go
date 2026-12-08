package store

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/build-great-products/cue/internal/task"
)

// MaxTaskWaits bounds the tasks one TaskWaits read returns.
const MaxTaskWaits = 1000

// TaskWait is how long one task waited for the agent. Every time is read
// from what the ledger already records: the Slack message timestamp, the
// task's state events, and its confirmed replies.
type TaskWait struct {
	TaskID  string
	State   task.State
	Text    string
	Source  string // "slack", "local", or a feeder's source name
	Author  string // the Slack sender's user ID, for Slack tasks
	Channel string // the Slack channel ID, for Slack tasks
	// ArrivedAt is when the task started waiting: the Slack message's own
	// timestamp, else the task's creation, else (for a task created queued)
	// the first time it left queued.
	ArrivedAt time.Time
	// ReadAt is the first sign the agent took the task up: its first move to
	// working, its first confirmed reply, or its first move to done,
	// whichever came first. Nil while it is still unread.
	ReadAt *time.Time
	// RepliedAt is the first confirmed reply: a Slack post or file upload
	// related to the task, or a reply adapter run.
	RepliedAt *time.Time
	// DoneAt is the first move to done.
	DoneAt *time.Time
}

// TaskWaitsResult is the tasks created at or after Since, newest first, and
// the ledger clock's time of the read. Truncated reports that more than
// MaxTaskWaits tasks matched and the oldest were left out.
type TaskWaitsResult struct {
	Now       time.Time
	Since     time.Time
	Tasks     []TaskWait
	Truncated bool
}

// TaskWaits reads the wait times of tasks created in the last window. An
// empty source selects every task except plain local ones (those created by
// task create without --source, which are the agent's own notes rather than
// incoming messages); "local", "slack", or a feeder name selects only that
// source. A non-empty author selects only Slack tasks from that user. A task
// created queued and never opened is promised work, not unread, and is left
// out.
func (s *Store) TaskWaits(ctx context.Context, window time.Duration, source, author string) (TaskWaitsResult, error) {
	now := s.clock.Now().UTC()
	out := TaskWaitsResult{Now: now, Since: now.Add(-window), Tasks: []TaskWait{}}
	since := unix(out.Since)
	rows, err := s.db.QueryContext(ctx, `SELECT t.task_id,t.state,t.text,t.source_kind,t.created_at,
		x.source_name,s.author_user_id,s.channel_id,s.message_ts,
		(SELECT e.prior_state FROM task_state_events e WHERE e.task_id=t.task_id ORDER BY e.committed_at,e.rowid LIMIT 1),
		(SELECT min(e.committed_at) FROM task_state_events e WHERE e.task_id=t.task_id AND e.prior_state='queued'),
		(SELECT min(e.committed_at) FROM task_state_events e WHERE e.task_id=t.task_id AND e.new_state='working'),
		(SELECT min(e.committed_at) FROM task_state_events e WHERE e.task_id=t.task_id AND e.new_state='done'),
		r.at, a.at
		FROM tasks t
		LEFT JOIN slack_task_sources s ON s.task_id=t.task_id
		LEFT JOIN task_sources x ON x.task_id=t.task_id
		LEFT JOIN (SELECT related_task_id AS id,min(completed_at_us) AS at FROM slack_effects
			WHERE state='confirmed' AND updated_at_us>=? AND kind IN ('send','file_upload') AND related_task_id IS NOT NULL
			GROUP BY related_task_id) r ON r.id=t.task_id
		LEFT JOIN (SELECT related_task_id AS id,min(completed_at_us) AS at FROM reply_adapter_effects
			WHERE state='confirmed' AND updated_at_us>=?
			GROUP BY related_task_id) a ON a.id=t.task_id
		WHERE t.created_at>=?
		ORDER BY t.created_at DESC,t.task_id DESC`, since, since, since)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var w TaskWait
		var sourceKind string
		var created int64
		var sourceName, authorID, channelID, messageTS, firstPrior sql.NullString
		var leftQueued, working, done, slackReply, adapterReply sql.NullInt64
		if err := rows.Scan(&w.TaskID, &w.State, &w.Text, &sourceKind, &created, &sourceName, &authorID, &channelID, &messageTS, &firstPrior, &leftQueued, &working, &done, &slackReply, &adapterReply); err != nil {
			return out, err
		}
		w.Source = sourceKind
		if sourceName.Valid {
			w.Source = sourceName.String
		}
		w.Author, w.Channel = authorID.String, channelID.String
		if source == "" && w.Source == "local" || source != "" && w.Source != source || author != "" && w.Author != author {
			continue
		}
		arrived := created
		if ts, ok := slackMicros(messageTS.String); ok {
			arrived = ts
		}
		initial := w.State
		if firstPrior.Valid {
			initial = task.State(firstPrior.String)
		}
		if initial == task.Queued {
			if !leftQueued.Valid {
				continue
			}
			arrived = leftQueued.Int64
		}
		w.ArrivedAt = time.UnixMicro(arrived).UTC()
		w.RepliedAt = earliest(slackReply, adapterReply)
		w.DoneAt = earliest(done)
		w.ReadAt = earliest(working, slackReply, adapterReply, done)
		if len(out.Tasks) == MaxTaskWaits {
			out.Truncated = true
			break
		}
		out.Tasks = append(out.Tasks, w)
	}
	return out, rows.Err()
}

// slackMicros converts a Slack timestamp (seconds, a dot, and exactly six
// digits of microseconds) to Unix microseconds.
func slackMicros(ts string) (int64, bool) {
	seconds, micros, ok := strings.Cut(ts, ".")
	if !ok || len(micros) != 6 {
		return 0, false
	}
	value, err := strconv.ParseInt(seconds+micros, 10, 64)
	return value, err == nil && value > 0
}

// earliest is the earliest of the valid microsecond times, or nil.
func earliest(values ...sql.NullInt64) *time.Time {
	var best *int64
	for i := range values {
		if values[i].Valid && (best == nil || values[i].Int64 < *best) {
			best = &values[i].Int64
		}
	}
	if best == nil {
		return nil
	}
	t := time.UnixMicro(*best).UTC()
	return &t
}
