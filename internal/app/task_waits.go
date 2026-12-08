package app

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/build-great-products/cue/internal/protocol"
	"github.com/build-great-products/cue/internal/slackapi"
	"github.com/build-great-products/cue/internal/task"
)

// taskWaitsTyped is `cue task waits`: how long recent tasks waited to be
// read, answered, and done.
func (a App) taskWaitsTyped(since, source, author string, jsonOut bool) error {
	window, err := parseWaitWindow(since)
	if err != nil {
		return err
	}
	if source != "" && source != "local" && source != "slack" && !task.ValidSourceName(source) {
		return usage("--source must be slack, local, or a feeder's source name")
	}
	if author != "" && slackapi.ValidateUserID(author) != nil {
		return usage("--author must be a Slack user ID such as U012ABCDEF")
	}
	c, err := loadCommandConfig()
	if err != nil {
		return err
	}
	params := protocol.TaskWaitsParams{WindowSeconds: int64(window / time.Second), Source: source, Author: author}
	out, err := a.gatewayCall(c, "task.waits", "req_read_task_waits", params, protocol.CapabilityTaskWaits)
	if err != nil {
		return mutationJSONError(err, false, jsonOut, "req_read_task_waits")
	}
	if jsonOut {
		return a.render(out, true)
	}
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	var waits protocol.TaskWaitsDTO
	if err := json.Unmarshal(b, &waits); err != nil {
		return err
	}
	_, err = fmt.Fprint(a.Out, renderTaskWaits(waits, since))
	return err
}

// parseWaitWindow reads --since: a Go duration such as 24h or 90m, or a
// whole number of days such as 7d. The default is 24h.
func parseWaitWindow(value string) (time.Duration, error) {
	if value == "" {
		return 24 * time.Hour, nil
	}
	var window time.Duration
	var err error
	if days, ok := strings.CutSuffix(value, "d"); ok {
		var n int
		n, err = strconv.Atoi(days)
		window = time.Duration(n) * 24 * time.Hour
	} else {
		window, err = time.ParseDuration(value)
	}
	if err != nil || window < time.Second || window > protocol.MaxTaskWaitsWindowSeconds*time.Second {
		return 0, usage("--since must be a duration from 1s to 90d, such as 24h, 90m, or 7d")
	}
	return window, nil
}

func renderTaskWaits(w protocol.TaskWaitsDTO, since string) string {
	if since == "" {
		since = "24h"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Tasks in the last %s: %d", since, w.Count)
	if w.Truncated {
		fmt.Fprintf(&b, " (the newest %d; older ones left out)", w.Count)
	}
	b.WriteString("\n")
	stats := func(label string, s protocol.WaitStatsDTO) {
		if s.Count == 0 {
			fmt.Fprintf(&b, "%-12s none\n", label)
			return
		}
		fmt.Fprintf(&b, "%-12s n=%d  median %s  p90 %s  max %s\n", label, s.Count, formatWait(s.MedianMS), formatWait(s.P90MS), formatWait(s.MaxMS))
	}
	stats("Read:", w.Read)
	stats("First reply:", w.FirstReply)
	stats("Done:", w.Done)
	if w.Unread > 0 && w.OldestUnreadMS != nil {
		fmt.Fprintf(&b, "Unread now:  %d, oldest waiting %s\n", w.Unread, formatWait(*w.OldestUnreadMS))
	}
	if len(w.Slowest) > 0 {
		b.WriteString("Slowest to read:\n")
		for _, t := range w.Slowest {
			wait := ""
			if t.ReadMS != nil {
				wait = formatWait(*t.ReadMS)
			} else if t.WaitingMS != nil {
				wait = formatWait(*t.WaitingMS) + " (unread)"
			}
			who := t.Source
			if t.Author != "" {
				who += " " + t.Author
			}
			fmt.Fprintf(&b, "  %-9s %s  %s  %s\n", wait, t.TaskID, who, escapeTerminal(t.Text))
		}
	}
	return b.String()
}

// formatWait renders milliseconds compactly: 45s, 3m12s, 2h05m, 3d04h.
func formatWait(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int64(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int64(d/time.Minute), int64(d%time.Minute/time.Second))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int64(d/time.Hour), int64(d%time.Hour/time.Minute))
	default:
		return fmt.Sprintf("%dd%02dh", int64(d/(24*time.Hour)), int64(d%(24*time.Hour)/time.Hour))
	}
}
