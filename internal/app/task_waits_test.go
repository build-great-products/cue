package app

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/build-great-products/cue/internal/protocol"
)

// TestTaskWaitsRequest locks the wire shape of task waits and that it needs
// task_waits_v1.
func TestTaskWaitsRequest(t *testing.T) {
	endpoint := characterizationEndpoint(t)
	cases := []struct {
		args   []string
		params protocol.TaskWaitsParams
	}{
		{[]string{"task", "waits"}, protocol.TaskWaitsParams{WindowSeconds: 86400}},
		{[]string{"task", "waits", "--since", "90m", "--source", "slack", "--author", "U0GEORGE", "--json"}, protocol.TaskWaitsParams{WindowSeconds: 5400, Source: "slack", Author: "U0GEORGE"}},
		{[]string{"task", "waits", "--since", "7d"}, protocol.TaskWaitsParams{WindowSeconds: 7 * 86400}},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			requests := serveCharacterizationGatewayWith(t, endpoint, []string{protocol.CapabilityTaskWaits})
			var stdout, stderr bytes.Buffer
			if exit := (App{Out: &stdout, Err: &stderr, Version: "characterization"}).Run(context.Background(), tc.args); exit != ExitSuccess {
				t.Fatalf("exit=%d stdout=%q stderr=%q", exit, stdout.String(), stderr.String())
			}
			req := <-requests
			var got protocol.TaskWaitsParams
			if req.Command != "task.waits" || json.Unmarshal(req.Params, &got) != nil || got != tc.params {
				t.Fatalf("command=%q params=%s want %+v", req.Command, req.Params, tc.params)
			}
		})
	}
	t.Run("old gateway", func(t *testing.T) {
		_ = serveCharacterizationGatewayWith(t, endpoint, []string{protocol.CapabilityLocalTasks})
		var stdout, stderr bytes.Buffer
		if exit := (App{Out: &stdout, Err: &stderr, Version: "characterization"}).Run(context.Background(), []string{"task", "waits"}); exit != ExitUnsupported {
			t.Fatalf("exit=%d stderr=%q", exit, stderr.String())
		}
	})
}

func TestTaskWaitsFlagsAreValidatedLocally(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(root, "state"))
	for _, args := range [][]string{
		{"task", "waits", "--since", "soon"},
		{"task", "waits", "--since", "0s"},
		{"task", "waits", "--since", "-1h"},
		{"task", "waits", "--since", "91d"},
		{"task", "waits", "--source", "Not Valid"},
		{"task", "waits", "--author", "george"},
	} {
		var stdout, stderr bytes.Buffer
		if exit := (App{Out: &stdout, Err: &stderr}).Run(context.Background(), args); exit != ExitUsage {
			t.Errorf("Run(%q) exit=%d stderr=%q", args, exit, stderr.String())
		}
	}
}

func TestParseWaitWindow(t *testing.T) {
	for value, want := range map[string]time.Duration{"": 24 * time.Hour, "24h": 24 * time.Hour, "90m": 90 * time.Minute, "7d": 7 * 24 * time.Hour, "90d": 90 * 24 * time.Hour} {
		if got, err := parseWaitWindow(value); err != nil || got != want {
			t.Errorf("parseWaitWindow(%q) = %v, %v; want %v", value, got, err, want)
		}
	}
}

func TestFormatWait(t *testing.T) {
	for ms, want := range map[int64]string{0: "0s", 999: "0s", 45_000: "45s", 192_000: "3m12s", 7_500_000: "2h05m", 273_600_000: "3d04h"} {
		if got := formatWait(ms); got != want {
			t.Errorf("formatWait(%d) = %q, want %q", ms, got, want)
		}
	}
}

func TestRenderTaskWaits(t *testing.T) {
	ms := func(v int64) *int64 { return &v }
	got := renderTaskWaits(protocol.TaskWaitsDTO{
		Count:          3,
		Read:           protocol.WaitStatsDTO{Count: 2, MedianMS: 45_000, P90MS: 192_000, MaxMS: 192_000},
		FirstReply:     protocol.WaitStatsDTO{Count: 1, MedianMS: 300_000, P90MS: 300_000, MaxMS: 300_000},
		Unread:         1,
		OldestUnreadMS: ms(600_000),
		Slowest: []protocol.TaskWaitDTO{
			{TaskID: "AbCdEfGhIjKlMnOpQrStUv", Source: "slack", Author: "U0ROSS", Text: "is the \x1b[31mdemo up?", WaitingMS: ms(600_000)},
			{TaskID: "ZyXwVuTsRqPoNmLkJiHgFe", Source: "factory", Text: "New comment on #12", ReadMS: ms(192_000)},
		},
	}, "")
	want := `Tasks in the last 24h: 3
Read:        n=2  median 45s  p90 3m12s  max 3m12s
First reply: n=1  median 5m00s  p90 5m00s  max 5m00s
Done:        none
Unread now:  1, oldest waiting 10m00s
Slowest to read:
  10m00s (unread) AbCdEfGhIjKlMnOpQrStUv  slack U0ROSS  is the \u001b[31mdemo up?
  3m12s     ZyXwVuTsRqPoNmLkJiHgFe  factory  New comment on #12
`
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
