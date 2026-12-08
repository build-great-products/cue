package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// waitsLedger is a store whose clock reads base, with tasks written as raw
// rows so every timestamp can be placed exactly. Times are seconds after
// (or, negative, before) base.
type waitsLedger struct {
	t       *testing.T
	s       *Store
	base    time.Time
	effects *int
}

func newWaitsLedger(t *testing.T) waitsLedger {
	s := testStore(t)
	return waitsLedger{t: t, s: s, base: s.clock.Now(), effects: new(int)}
}

func (l waitsLedger) us(seconds int) int64 {
	return l.base.Add(time.Duration(seconds) * time.Second).UnixMicro()
}

func (l waitsLedger) exec(query string, args ...any) {
	l.t.Helper()
	if _, err := l.s.db.Exec(query, args...); err != nil {
		l.t.Fatalf("%s: %v", query, err)
	}
}

func (l waitsLedger) task(id, state, kind string, created int) {
	l.t.Helper()
	l.exec(`INSERT INTO tasks(task_id,version,state,text,source_kind,created_at,updated_at,done_at) VALUES(?,1,?,?,?,?,?,NULL)`, id, state, "text of "+id, kind, l.us(created), l.us(created))
}

func (l waitsLedger) event(id, prior, next string, at int) {
	l.t.Helper()
	l.exec(`INSERT INTO task_state_events(event_id,task_id,prior_state,new_state,actor,note,request_id,committed_at) VALUES(?,?,?,?,'local',NULL,?,?)`, id+prior+next, id, prior, next, "req-"+id+prior+next, l.us(at))
}

// slack makes id a Slack task from author whose message was posted at
// posted and admitted at created.
func (l waitsLedger) slack(id, author string, posted, created int) {
	l.t.Helper()
	l.task(id, "open", "slack", created)
	ts := fmt.Sprintf("%d.%06d", l.us(posted)/1e6, l.us(posted)%1e6)
	l.exec(`INSERT INTO slack_source_events(source_event_id,event_kind,received_at_us,committed_at_us,admission_result,task_id,task_version,changed,last_seen_at_us) VALUES(?,'message',?,?,'admitted',?,1,1,?)`, "Ev"+id, l.us(created), l.us(created), id, l.us(created))
	l.exec(`INSERT INTO slack_task_sources(task_id,initial_source_event_id,team_id,channel_id,author_user_id,message_ts,thread_ts,latest_event_at_us,created_at_us,updated_at_us) VALUES(?,?,'T1','C1',?,?,?,?,?,?)`, id, "Ev"+id, author, ts, ts, l.us(created), l.us(created), l.us(created))
}

func (l waitsLedger) reply(id, kind, state string, at int) {
	l.t.Helper()
	*l.effects++
	l.exec(`INSERT INTO slack_effects(effect_id,idempotency_key,related_task_id,kind,team_id,channel_id,text,payload_hash,state,attempt_count,prepared_at_us,submitted_at_us,completed_at_us,unfurl,created_at_us,updated_at_us) VALUES(?,?,?,?,'T1','C1','reply',?,?,1,?,?,?,CASE WHEN ?='send' THEN 0 END,?,?)`,
		fmt.Sprintf("E%021d", *l.effects), fmt.Sprintf("key-%d", *l.effects), id, kind, fmt.Sprintf("%064d", 0), state, l.us(at), l.us(at), l.us(at), kind, l.us(at), l.us(at))
}

func waitsByID(r TaskWaitsResult) map[string]TaskWait {
	out := map[string]TaskWait{}
	for _, w := range r.Tasks {
		out[w.TaskID] = w
	}
	return out
}

func TestTaskWaitsMeasuresReadReplyAndDoneFromRecordedTimes(t *testing.T) {
	l := newWaitsLedger(t)
	// A Slack message posted 600s ago, admitted 5s later, taken up 300s
	// after it was posted, answered after 360s, and done after 400s.
	l.slack("AAAAAAAAAAAAAAAAAAAAA1", "U0GEORGE", -600, -595)
	l.event("AAAAAAAAAAAAAAAAAAAAA1", "open", "working", -300)
	l.reply("AAAAAAAAAAAAAAAAAAAAA1", "react", "confirmed", -310) // a lifecycle reaction is not a reply
	l.reply("AAAAAAAAAAAAAAAAAAAAA1", "send", "failed", -250)     // a failed post is not a reply
	l.reply("AAAAAAAAAAAAAAAAAAAAA1", "send", "confirmed", -240)
	l.event("AAAAAAAAAAAAAAAAAAAAA1", "working", "done", -200)
	l.exec(`UPDATE tasks SET state='done',done_at=? WHERE task_id='AAAAAAAAAAAAAAAAAAAAA1'`, l.us(-200))
	// A reply before working counts as the read.
	l.slack("AAAAAAAAAAAAAAAAAAAAA2", "U0ROSS", -100, -100)
	l.reply("AAAAAAAAAAAAAAAAAAAAA2", "send", "confirmed", -90)
	l.event("AAAAAAAAAAAAAAAAAAAAA2", "open", "working", -80)
	// A feeder task still unread.
	l.task("AAAAAAAAAAAAAAAAAAAAA3", "open", "local", -50)
	l.exec(`INSERT INTO task_sources(task_id,source_name,created_at) VALUES('AAAAAAAAAAAAAAAAAAAAA3','factory',?)`, l.us(-50))
	// A task done straight from open was read when it was done.
	l.task("AAAAAAAAAAAAAAAAAAAAA4", "open", "local", -40)
	l.exec(`INSERT INTO task_sources(task_id,source_name,created_at) VALUES('AAAAAAAAAAAAAAAAAAAAA4','crm',?)`, l.us(-40))
	l.event("AAAAAAAAAAAAAAAAAAAAA4", "open", "done", -10)
	l.exec(`UPDATE tasks SET state='done',done_at=? WHERE task_id='AAAAAAAAAAAAAAAAAAAAA4'`, l.us(-10))
	// Left out: a plain local task, a task from before the window, a task
	// created queued and never opened.
	l.task("AAAAAAAAAAAAAAAAAAAAA5", "open", "local", -30)
	l.slack("AAAAAAAAAAAAAAAAAAAAA6", "U0GEORGE", -90000, -90000)
	l.task("AAAAAAAAAAAAAAAAAAAAA7", "queued", "local", -20)
	l.exec(`INSERT INTO task_sources(task_id,source_name,created_at) VALUES('AAAAAAAAAAAAAAAAAAAAA7','factory',?)`, l.us(-20))
	// Created queued, opened later: it starts waiting when it is opened.
	l.task("AAAAAAAAAAAAAAAAAAAAA8", "working", "local", -1000)
	l.exec(`INSERT INTO task_sources(task_id,source_name,created_at) VALUES('AAAAAAAAAAAAAAAAAAAAA8','factory',?)`, l.us(-1000))
	l.event("AAAAAAAAAAAAAAAAAAAAA8", "queued", "open", -60)
	l.event("AAAAAAAAAAAAAAAAAAAAA8", "open", "working", -45)

	got, err := l.s.TaskWaits(context.Background(), 24*time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Now.Equal(l.base) || !got.Since.Equal(l.base.Add(-24*time.Hour)) || got.Truncated {
		t.Fatalf("now=%v since=%v truncated=%v", got.Now, got.Since, got.Truncated)
	}
	ids := []string{}
	for _, w := range got.Tasks {
		ids = append(ids, w.TaskID[20:])
	}
	if fmt.Sprint(ids) != "[A4 A3 A2 A1 A8]" {
		t.Fatalf("tasks newest first = %v", ids)
	}
	at := func(seconds int) time.Time { return l.base.Add(time.Duration(seconds) * time.Second) }
	same := func(name string, got *time.Time, want int, set bool) {
		t.Helper()
		if (got != nil) != set || (set && !got.Equal(at(want))) {
			t.Errorf("%s = %v, want %v (set=%v)", name, got, at(want), set)
		}
	}
	w := waitsByID(got)
	a1 := w["AAAAAAAAAAAAAAAAAAAAA1"]
	if a1.Source != "slack" || a1.Author != "U0GEORGE" || a1.Channel != "C1" || a1.Text != "text of AAAAAAAAAAAAAAAAAAAAA1" || !a1.ArrivedAt.Equal(at(-600)) {
		t.Fatalf("A1 = %+v", a1)
	}
	same("A1 read", a1.ReadAt, -300, true)
	same("A1 replied", a1.RepliedAt, -240, true)
	same("A1 done", a1.DoneAt, -200, true)
	a2 := w["AAAAAAAAAAAAAAAAAAAAA2"]
	same("A2 read", a2.ReadAt, -90, true)
	same("A2 done", a2.DoneAt, 0, false)
	a3 := w["AAAAAAAAAAAAAAAAAAAAA3"]
	if a3.Source != "factory" || a3.Author != "" || !a3.ArrivedAt.Equal(at(-50)) {
		t.Fatalf("A3 = %+v", a3)
	}
	same("A3 read", a3.ReadAt, 0, false)
	same("A4 read", w["AAAAAAAAAAAAAAAAAAAAA4"].ReadAt, -10, true)
	a8 := w["AAAAAAAAAAAAAAAAAAAAA8"]
	if !a8.ArrivedAt.Equal(at(-60)) {
		t.Fatalf("A8 arrived %v, want when it left queued", a8.ArrivedAt)
	}
	same("A8 read", a8.ReadAt, -45, true)

	for _, tc := range []struct{ source, author, want string }{
		{"slack", "", "[A2 A1]"},
		{"local", "", "[A5]"},
		{"factory", "", "[A3 A8]"},
		{"", "U0ROSS", "[A2]"},
	} {
		got, err := l.s.TaskWaits(context.Background(), 24*time.Hour, tc.source, tc.author)
		if err != nil {
			t.Fatal(err)
		}
		ids := []string{}
		for _, w := range got.Tasks {
			ids = append(ids, w.TaskID[20:])
		}
		if fmt.Sprint(ids) != tc.want {
			t.Errorf("source=%q author=%q: %v, want %s", tc.source, tc.author, ids, tc.want)
		}
	}
}

func TestTaskWaitsKeepsTheNewestWhenTruncated(t *testing.T) {
	l := newWaitsLedger(t)
	for i := 0; i <= MaxTaskWaits; i++ {
		id := fmt.Sprintf("W%021d", i)
		l.task(id, "open", "local", -2000+i)
		l.exec(`INSERT INTO task_sources(task_id,source_name,created_at) VALUES(?,'factory',?)`, id, l.us(-2000+i))
	}
	got, err := l.s.TaskWaits(context.Background(), time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || len(got.Tasks) != MaxTaskWaits || got.Tasks[0].TaskID != fmt.Sprintf("W%021d", MaxTaskWaits) {
		t.Fatalf("truncated=%v len=%d first=%s", got.Truncated, len(got.Tasks), got.Tasks[0].TaskID)
	}
}
