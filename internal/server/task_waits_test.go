package server

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/build-great-products/cue/internal/protocol"
	"github.com/build-great-products/cue/internal/store"
	"github.com/build-great-products/cue/internal/task"
)

func TestTaskWaitsDTOSummarizesEachWait(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	at := func(seconds int) *time.Time {
		v := now.Add(time.Duration(seconds) * time.Second)
		return &v
	}
	result := store.TaskWaitsResult{Now: now, Since: now.Add(-24 * time.Hour)}
	// Ten Slack tasks read 10s, 20s, ... 100s after they arrived, the
	// even ones answered 5s after that, and the first done after 300s.
	for i := 1; i <= 10; i++ {
		w := store.TaskWait{TaskID: fmt.Sprintf("T%02d", i), State: task.Working, Source: "slack", Author: "U0GEORGE", Channel: "C1", Text: "message", ArrivedAt: *at(-1000), ReadAt: at(-1000 + 10*i)}
		if i%2 == 0 {
			w.RepliedAt = at(-1000 + 10*i + 5)
		}
		result.Tasks = append(result.Tasks, w)
	}
	result.Tasks[0].DoneAt = at(-700)
	// Two still unread: 50s and 150s so far.
	result.Tasks = append(result.Tasks,
		store.TaskWait{TaskID: "U1", State: task.Open, Source: "factory", Text: strings.Repeat("long text ", 20), ArrivedAt: *at(-50)},
		store.TaskWait{TaskID: "U2", State: task.Open, Source: "slack", Author: "U0ROSS", Text: "line one\nline two", ArrivedAt: *at(-150)},
	)

	got := taskWaitsDTO(result)
	if got.Count != 12 || got.Since != "2026-12-08T12:00:00.000000Z" || got.GeneratedAt != "2026-12-09T12:00:00.000000Z" {
		t.Fatalf("header: %+v", got)
	}
	if want := (protocol.WaitStatsDTO{Count: 10, MedianMS: 50_000, P90MS: 90_000, MaxMS: 100_000}); got.Read != want {
		t.Errorf("read = %+v, want %+v", got.Read, want)
	}
	if want := (protocol.WaitStatsDTO{Count: 5, MedianMS: 65_000, P90MS: 105_000, MaxMS: 105_000}); got.FirstReply != want {
		t.Errorf("first reply = %+v, want %+v", got.FirstReply, want)
	}
	if want := (protocol.WaitStatsDTO{Count: 1, MedianMS: 300_000, P90MS: 300_000, MaxMS: 300_000}); got.Done != want {
		t.Errorf("done = %+v, want %+v", got.Done, want)
	}
	if got.Unread != 2 || got.OldestUnreadMS == nil || *got.OldestUnreadMS != 150_000 {
		t.Errorf("unread = %d oldest = %v", got.Unread, got.OldestUnreadMS)
	}
	slowest := []string{}
	for _, s := range got.Slowest {
		slowest = append(slowest, s.TaskID)
	}
	if strings.Join(slowest, " ") != "U2 T10 T09 T08 T07" {
		t.Errorf("slowest = %v", slowest)
	}
	u2 := got.Slowest[0]
	if u2.ReadMS != nil || u2.WaitingMS == nil || *u2.WaitingMS != 150_000 || u2.Text != "line one line two" || u2.Author != "U0ROSS" {
		t.Errorf("U2 = %+v", u2)
	}
	u1 := got.Tasks[10]
	if len([]rune(u1.Text)) != waitTextLimit || !strings.HasSuffix(u1.Text, "…") {
		t.Errorf("U1 text = %q", u1.Text)
	}
	if t1 := got.Tasks[0]; t1.ReadMS == nil || *t1.ReadMS != 10_000 || t1.FirstReplyMS != nil || t1.DoneMS == nil || *t1.DoneMS != 300_000 || t1.WaitingMS != nil {
		t.Errorf("T01 = %+v", t1)
	}
}

func TestTaskWaitsDTOWithNoTasks(t *testing.T) {
	got := taskWaitsDTO(store.TaskWaitsResult{Now: time.Unix(1, 0), Since: time.Unix(0, 0)})
	if got.Count != 0 || got.Read != (protocol.WaitStatsDTO{}) || got.OldestUnreadMS != nil || got.Slowest == nil || got.Tasks == nil {
		t.Fatalf("empty = %+v", got)
	}
}
