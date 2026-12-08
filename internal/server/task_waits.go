package server

import (
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/build-great-products/cue/internal/protocol"
	"github.com/build-great-products/cue/internal/store"
)

// waitTextLimit caps each task's text in a task.waits result, in runes.
const waitTextLimit = 80

// taskWaitsDTO summarizes a task.waits read: count, median, p90 and max of
// each wait over the tasks that reached it, the unread tasks, and the five
// tasks slowest to be read.
func taskWaitsDTO(r store.TaskWaitsResult) protocol.TaskWaitsDTO {
	out := protocol.TaskWaitsDTO{Since: stamp(r.Since), GeneratedAt: stamp(r.Now), Count: len(r.Tasks), Slowest: []protocol.TaskWaitDTO{}, Tasks: make([]protocol.TaskWaitDTO, len(r.Tasks)), Truncated: r.Truncated}
	var read, replied, done []int64
	for i, w := range r.Tasks {
		row := protocol.TaskWaitDTO{TaskID: w.TaskID, State: string(w.State), Source: w.Source, Author: w.Author, Channel: w.Channel, Text: waitText(w.Text), ArrivedAt: stamp(w.ArrivedAt)}
		row.ReadMS = sinceArrival(w.ArrivedAt, w.ReadAt)
		row.FirstReplyMS = sinceArrival(w.ArrivedAt, w.RepliedAt)
		row.DoneMS = sinceArrival(w.ArrivedAt, w.DoneAt)
		if row.ReadMS != nil {
			read = append(read, *row.ReadMS)
		} else {
			row.WaitingMS = sinceArrival(w.ArrivedAt, &r.Now)
			out.Unread++
			if out.OldestUnreadMS == nil || *row.WaitingMS > *out.OldestUnreadMS {
				out.OldestUnreadMS = row.WaitingMS
			}
		}
		if row.FirstReplyMS != nil {
			replied = append(replied, *row.FirstReplyMS)
		}
		if row.DoneMS != nil {
			done = append(done, *row.DoneMS)
		}
		out.Tasks[i] = row
	}
	out.Read, out.FirstReply, out.Done = waitStats(read), waitStats(replied), waitStats(done)

	slowest := append([]protocol.TaskWaitDTO(nil), out.Tasks...)
	sort.SliceStable(slowest, func(i, j int) bool { return readWait(slowest[i]) > readWait(slowest[j]) })
	if len(slowest) > 5 {
		slowest = slowest[:5]
	}
	out.Slowest = append(out.Slowest, slowest...)
	return out
}

// readWait is how long a task waited to be read, or has waited so far.
func readWait(t protocol.TaskWaitDTO) int64 {
	if t.ReadMS != nil {
		return *t.ReadMS
	}
	return *t.WaitingMS
}

// sinceArrival is the milliseconds from arrival to at, never negative, or
// nil when at is nil.
func sinceArrival(arrived time.Time, at *time.Time) *int64 {
	if at == nil {
		return nil
	}
	ms := max(at.Sub(arrived).Milliseconds(), 0)
	return &ms
}

// waitStats uses the nearest-rank percentile, so every figure is a wait
// that actually happened.
func waitStats(values []int64) protocol.WaitStatsDTO {
	if len(values) == 0 {
		return protocol.WaitStatsDTO{}
	}
	sorted := append([]int64(nil), values...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	rank := func(p int) int64 { return sorted[(p*len(sorted)+99)/100-1] }
	return protocol.WaitStatsDTO{Count: len(sorted), MedianMS: rank(50), P90MS: rank(90), MaxMS: sorted[len(sorted)-1]}
}

// waitText is a task's text on one line, cut to waitTextLimit runes.
func waitText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= waitTextLimit {
		return text
	}
	runes := []rune(text)
	return string(runes[:waitTextLimit-1]) + "…"
}
