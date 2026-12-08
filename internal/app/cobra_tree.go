package app

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/build-great-products/cue/internal/protocol"
)

// CommandMetadata describes the read-only, capability, and handler properties
// recorded on every leaf as Cobra annotations.
type CommandMetadata struct {
	ReadOnly          bool
	GatewayCapability string
	Handler           string
}

const (
	annotationReadOnly   = "cue.read_only"
	annotationCapability = "cue.gateway_capability"
	annotationHandler    = "cue.handler"
)

// NewCommandTree returns the complete Cobra command tree that App.Execute runs.
func (a App) NewCommandTree() *cobra.Command {
	root := &cobra.Command{
		Use:                        "cue",
		Short:                      "Cue is a durable local work coordinator.",
		Long:                       "Cue coordinates durable local tasks and explicit Slack operations.",
		Example:                    "  cue task list\n  cue doctor",
		SilenceUsage:               true,
		SilenceErrors:              true,
		SuggestionsMinimumDistance: 3,
		Version:                    a.Version,
		Args:                       noArgsWithSuggestions,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
	}
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetFlagErrorFunc(flagSuggestionError)
	root.SetVersionTemplate("{{.Version}}\n")
	root.AddCommand(&cobra.Command{Use: "version", Short: "Print the Cue version.", Long: "Print the Cue version.", Example: "  cue version", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		_, err := fmt.Fprintln(cmd.OutOrStdout(), a.Version)
		return err
	}})
	root.AddCommand(commandBranch("config", "Inspect or stage configuration."), commandBranch("gateway", "Run or inspect the local gateway."), commandBranch("task", "Manage durable tasks."), commandBranch("slack", "Read and operate in admitted Slack channels."), commandBranch("effect", "Inspect durable Slack effects."), commandBranch("file", "Inspect or retrieve admitted Slack files."))
	findCommand(root, []string{"config"}).AddCommand(commandBranch("secret", "Manage private Slack credentials."))
	root.AddCommand(a.cobraLeaf([]string{"setup"}, "Create private local configuration and state directories.", "cue setup [--json]", true, "", "setup", []flagSpec{boolFlag("json", "Render the result as JSON.")}, nil))
	root.AddCommand(a.statusCommand())
	root.AddCommand(a.cobraLeaf([]string{"doctor"}, "Run non-destructive local and gateway diagnostics.", "cue doctor [--json]", true, protocol.CapabilityDoctor, "doctor", []flagSpec{boolFlag("json", "Render the report as JSON.")}, nil))
	root.AddCommand(a.cobraLeaf([]string{"purge"}, "Preview or confirm irreversible metadata removal.", "cue purge --before RFC3339 (--dry-run|--confirm) [--request-id ID] [--json]", false, protocol.CapabilityMetadataPurge, "purge", []flagSpec{trackedStringFlag("before", "RFC3339 cutoff for eligible metadata."), trackedBoolFlag("dry-run", "Preview removal without changing state."), trackedBoolFlag("confirm", "Confirm irreversible removal."), stringFlag("request-id", "Durable mutation request ID."), boolFlag("json", "Render the result as JSON.")}, []string{"before"}))

	for _, spec := range cobraLeafSpecs {
		parent := findCommand(root, spec.path[:len(spec.path)-1])
		parent.AddCommand(a.cobraLeaf(spec.path, spec.short, spec.use, spec.readOnly, spec.capability, spec.handler, spec.flags, spec.required))
	}
	return root
}

type cobraLeafSpec struct {
	path       []string
	short, use string
	readOnly   bool
	capability string
	handler    string
	flags      []flagSpec
	required   []string
}

type flagSpec struct {
	name, usage string
	bool        bool
	integer     bool
	repeat      bool
	tracked     bool
}

func stringFlag(name, usage string) flagSpec { return flagSpec{name: name, usage: usage} }
func repeatStringFlag(name, usage string) flagSpec {
	return flagSpec{name: name, usage: usage, repeat: true}
}
func intFlag(name, usage string) flagSpec  { return flagSpec{name: name, usage: usage, integer: true} }
func boolFlag(name, usage string) flagSpec { return flagSpec{name: name, usage: usage, bool: true} }
func trackedStringFlag(name, usage string) flagSpec {
	return flagSpec{name: name, usage: usage, tracked: true}
}
func trackedBoolFlag(name, usage string) flagSpec {
	return flagSpec{name: name, usage: usage, bool: true, tracked: true}
}

func commandBranch(use, short string) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Long: short, Example: "  cue " + use + " --help", Args: noArgsWithSuggestions, RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() }}
}

func noArgsWithSuggestions(cmd *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	best, distance, tied := "", -1, false
	for _, child := range cmd.Commands() {
		d := editDistance(args[0], child.Name())
		if distance == -1 || d < distance {
			best, distance, tied = child.Name(), d, false
		} else if d == distance {
			tied = true
		}
	}
	suggestion := ""
	if best != "" && !tied && highConfidenceTypo(args[0], best, distance) {
		suggestion = fmt.Sprintf("\n\nDid you mean %q?", best)
	}
	return fmt.Errorf("unknown command %q for %q%s", args[0], cmd.CommandPath(), suggestion)
}

// flagSuggestionError offers a correction only for a close spelling of a flag
// accepted by the command being parsed. It never examines operands.
func flagSuggestionError(cmd *cobra.Command, err error) error {
	const prefix = "unknown flag: --"
	message := err.Error()
	if !strings.HasPrefix(message, prefix) {
		return err
	}
	name := strings.Fields(strings.TrimPrefix(message, prefix))[0]
	best, distance, tied := "", -1, false
	cmd.Flags().VisitAll(func(flag *pflag.Flag) {
		d := editDistance(name, flag.Name)
		if distance == -1 || d < distance {
			best, distance, tied = flag.Name, d, false
		} else if d == distance {
			tied = true
		}
	})
	if best == "" || tied || !highConfidenceTypo(name, best, distance) {
		return err
	}
	return fmt.Errorf("%s\n\nDid you mean --%s?", message, best)
}

func highConfidenceTypo(input, candidate string, distance int) bool {
	return distance <= 1 || (len(candidate) >= 5 && len(input) >= 5 && distance == 2)
}

// editDistance treats a single adjacent transposition as one typo, so common
// errors such as --tezt can be corrected without broad fuzzy matching.
func editDistance(a, b string) int {
	rows := make([][]int, len(a)+1)
	for i := range rows {
		rows[i] = make([]int, len(b)+1)
		rows[i][0] = i
	}
	for j := range rows[0] {
		rows[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			rows[i][j] = min(rows[i-1][j]+1, rows[i][j-1]+1, rows[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				rows[i][j] = min(rows[i][j], rows[i-2][j-2]+1)
			}
		}
	}
	return rows[len(a)][len(b)]
}

func findCommand(root *cobra.Command, path []string) *cobra.Command {
	c := root
	for _, name := range path {
		for _, child := range c.Commands() {
			if child.Name() == name {
				c = child
				break
			}
		}
	}
	return c
}

func (a App) cobraLeaf(path []string, short, use string, readOnly bool, capability, handler string, flags []flagSpec, required []string) *cobra.Command {
	commandUse := strings.TrimPrefix(use, "cue ")
	if len(path) > 1 {
		commandUse = strings.TrimPrefix(commandUse, strings.Join(path[:len(path)-1], " ")+" ")
	}
	cmd := &cobra.Command{Use: commandUse, Short: short, Long: leafDescription(short, handler), Example: leafExample(use, handler), Args: cobra.ExactArgs(expectedArgs(handler)), Annotations: map[string]string{annotationReadOnly: fmt.Sprint(readOnly), annotationCapability: capability, annotationHandler: handler}}
	if handler == "task.create" {
		cmd.Aliases = []string{"add"}
	}
	if gatewayCallingHandler(handler) {
		cmd.Flags().String("timeout", "10s", "Maximum total time for gateway dial, handshake, and request.")
	}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		handlerApp := a
		handlerApp.ctx = cmd.Context()
		handlerApp.budget = &gatewayBudget{}
		if gatewayCallingHandler(handler) {
			value, _ := cmd.Flags().GetString("timeout")
			parsed, err := time.ParseDuration(value)
			if err != nil || parsed <= 0 {
				return usage("--timeout must be a positive duration")
			}
			handlerApp.timeout = parsed
		}
		return handlerApp.runtimeJSONError(cmd, handlerApp.runTypedCobraHandler(handler, cmd, args))
	}
	for _, f := range flags {
		switch {
		case f.tracked:
			cmd.Flags().Var(newTrackedFlag(f.bool), f.name, f.usage)
			if f.bool {
				cmd.Flags().Lookup(f.name).NoOptDefVal = "true"
			}
		case f.bool:
			cmd.Flags().Bool(f.name, false, f.usage)
		case f.integer:
			cmd.Flags().Int(f.name, 0, f.usage)
		case f.repeat:
			cmd.Flags().StringArray(f.name, nil, f.usage)
		default:
			cmd.Flags().String(f.name, "", f.usage)
		}
	}
	// Required combinations are validated by the request handlers so their
	// established, command-specific diagnostics remain intact.
	for _, group := range [][]string{{"text", "text-file", "stdin"}, {"state", "all"}, {"dry-run", "confirm"}} {
		present := true
		for _, name := range group {
			present = present && cmd.Flags().Lookup(name) != nil
		}
		if present {
			cmd.MarkFlagsMutuallyExclusive(group...)
		}
	}
	return cmd
}

// leafDescription keeps operational warnings next to the command syntax.
// Parsing and help stay side-effect free: this text is metadata only.
func leafExample(use, handler string) string {
	if handler == "task.reply" {
		return "  cue task reply TASK --stdin --done <<'REPLY'\n  Your multiline reply\n  REPLY"
	}
	return "  " + use
}

func leafDescription(short, handler string) string {
	description := short
	switch handler {
	case "task.create", "task.update", "task.reply", "slack.send", "slack.edit":
		description += "\n\nProvide exactly one of --text, --text-file, or --stdin. --text is literal and does not decode \\n; use --stdin or --text-file for exact multiline text."
	case "task.list":
		description += "\n\nUse either --state (queued, open, working, or done) or --all. Without either, open and working tasks are listed."
	case "task.waits":
		description += "\n\nA task arrives at its Slack message's timestamp (else when it was created, or when it left queued if it was created queued). Read is its first move to working, first confirmed reply, or first move to done, whichever is first; first reply is its first confirmed Slack post or reply adapter run; done is its first move to done. Each line gives the count, median, p90, and max over the tasks that got that far, then the five tasks slowest to be read, counting a task still unread by how long it has waited so far. --json adds every task with its source and Slack author."
	case "task.watch":
		description += "\n\nEach stdout line is one event: cursor=N change=created|edited|state task=ID version=N state=S source=local|slack|NAME channel=CHANNEL thread=THREAD_TS parent=TASK_ID key=KEY url=URL reply=CHANNEL:THREAD_TS via=ADAPTER text=ESCAPED (channel and thread are empty for non-Slack tasks; parent is set for a thread follow-up; NAME, key, url, reply, and via come from task create --source, --key, --url, --reply-slack, and --reply-via), or one JSON object with --json. Without a cursor, currently open tasks are emitted first. Queued tasks are never emitted; a queued task appears (change=state state=open) when it moves to open. Gateway reconnects are reported on stderr only. Watching never acknowledges or changes tasks."
	case "purge":
		description += "\n\nProvide --before and exactly one of --dry-run or --confirm. Warning: confirmed removal is irreversible."
	case "slack.file":
		description += "\n\nProvide at least one --file PATH."
	case "slack.delete", "effect.retry":
		description += "\n\nProvide a non-empty --reason."
	}
	if handler == "task.create" {
		description += "\n\n--source names the feeder that creates the task; --key, --url, and --reply-slack require it. With --key, a task that already has the same --source and --key is returned unchanged (changed=false) and nothing is created. --reply-slack CHANNEL:THREAD_TS names a Slack thread in the active workspace that task reply posts into; the bot must be a member of that channel. --reply-via NAME names a reply adapter from the gateway's config ([reply_adapters.NAME]) that task reply runs instead; a task has --reply-slack or --reply-via, not both, and an adapter the gateway does not have is refused.\n\n--state queued creates the task queued: promised work that does not wake task watch until it moves to open (task open). --title TEXT is an alternative to --text, --text-file, and --stdin: the task text is the title, then a blank line and --notes TEXT when given. cue task add is the same command."
	}
	switch handler {
	case "task.reply":
		description += " The task is a Slack task or a local task created with --reply-slack or --reply-via. Warning: --done completes the task only after Slack (or the reply adapter) confirms the reply; an adapter run whose outcome is unknown is never retried."
	case "effect.retry":
		description += " Warning: retrying an ambiguous effect requires --confirm-duplicate-risk and can duplicate external work."
	}
	return description
}

// gatewayCallingHandler deliberately excludes local setup/configuration and
// gateway run. Every leaf that opens the local protocol gets the shared bound.
func gatewayCallingHandler(handler string) bool {
	switch handler {
	case "gateway.reload", "gateway.status", "doctor", "purge", "task.create", "task.list", "task.show", "task.context", "task.watch", "task.update", "task.open", "task.working", "task.done", "task.queue", "task.reply", "task.waits", "effect.list", "effect.inspect", "effect.retry", "file.show", "file.get", "slack.history", "slack.thread", "slack.send", "slack.file", "slack.edit", "slack.delete", "slack.react", "slack.unreact":
		return true
	default:
		return false
	}
}

func (a App) runTypedCobraHandler(handler string, cmd *cobra.Command, args []string) error {
	jsonOut, _ := cmd.Flags().GetBool("json")
	switch handler {
	case "setup":
		return a.setupTyped(jsonOut)
	case "config.show":
		return a.configShowTyped(jsonOut)
	case "config.set":
		return a.configSetTyped(args[0], args[1], jsonOut)
	case "config.secret.set":
		stdin, _ := cmd.Flags().GetBool("stdin")
		return a.configSecretSetTyped(args[0], stdin)
	case "gateway.run":
		return a.gatewayRunTyped()
	case "gateway.reload":
		requestID, _ := cmd.Flags().GetString("request-id")
		return a.gatewayReloadTyped(requestID, jsonOut)
	case "gateway.status":
		return a.gatewayStatusTyped(jsonOut)
	case "doctor":
		return a.doctorTyped(jsonOut)
	case "purge":
		before := trackedString(cmd, "before")
		dryRun := trackedBool(cmd, "dry-run")
		confirm := trackedBool(cmd, "confirm")
		requestID, _ := cmd.Flags().GetString("request-id")
		return a.purgeTyped(before, dryRun, confirm, trackedOccurrences(cmd, "before"), trackedOccurrences(cmd, "dry-run"), trackedOccurrences(cmd, "confirm"), requestID, jsonOut)
	case "task.create", "task.update", "task.reply":
		text, _ := cmd.Flags().GetString("text")
		textFile, _ := cmd.Flags().GetString("text-file")
		stdin, _ := cmd.Flags().GetBool("stdin")
		requestID, _ := cmd.Flags().GetString("request-id")
		done, _ := cmd.Flags().GetBool("done")
		unfurl, _ := cmd.Flags().GetBool("unfurl")
		selector := ""
		if len(args) != 0 {
			selector = args[0]
		}
		var origin taskOrigin
		if handler == "task.create" {
			source, _ := cmd.Flags().GetString("source")
			key, _ := cmd.Flags().GetString("key")
			link, _ := cmd.Flags().GetString("url")
			reply, _ := cmd.Flags().GetString("reply-slack")
			via, _ := cmd.Flags().GetString("reply-via")
			if cmd.Flags().Changed("source") && source == "" || cmd.Flags().Changed("key") && key == "" || cmd.Flags().Changed("url") && link == "" || cmd.Flags().Changed("reply-slack") && reply == "" || cmd.Flags().Changed("reply-via") && via == "" {
				return usage("--source, --key, --url, --reply-slack, and --reply-via must not be empty")
			}
			state, _ := cmd.Flags().GetString("state")
			title, _ := cmd.Flags().GetString("title")
			notes, _ := cmd.Flags().GetString("notes")
			origin = taskOrigin{Source: source, Key: key, URL: link, ReplySlack: reply, ReplyVia: via, State: state, Title: title, Notes: notes, TitleSet: cmd.Flags().Changed("title"), NotesSet: cmd.Flags().Changed("notes")}
		}
		return a.taskTyped(strings.TrimPrefix(handler, "task."), selector, text, textFile, cmd.Flags().Changed("text"), cmd.Flags().Changed("text-file"), stdin, "", false, 0, "", done, unfurl, requestID, "", jsonOut, origin, outgoingFlags(cmd))
	case "task.list":
		state, _ := cmd.Flags().GetString("state")
		all, _ := cmd.Flags().GetBool("all")
		limit, _ := cmd.Flags().GetInt("limit")
		cursor, _ := cmd.Flags().GetString("cursor")
		return a.taskTyped("list", "", "", "", false, false, false, state, all, limit, "", false, false, "", cursor, jsonOut, taskOrigin{}, outgoing{})
	case "task.show":
		return a.taskTyped("show", args[0], "", "", false, false, false, "", false, 0, "", false, false, "", "", jsonOut, taskOrigin{}, outgoing{})
	case "task.context":
		limit, _ := cmd.Flags().GetInt("thread-limit")
		return a.taskContextTyped(args[0], limit, jsonOut)
	case "task.watch":
		since, _ := cmd.Flags().GetString("since")
		cursorFile, _ := cmd.Flags().GetString("cursor-file")
		noBacklog, _ := cmd.Flags().GetBool("no-backlog")
		stateChanges, _ := cmd.Flags().GetBool("state-changes")
		interval, _ := cmd.Flags().GetString("interval")
		return a.taskWatchTyped(taskWatchOptions{since: since, sinceSet: cmd.Flags().Changed("since"), cursorFile: cursorFile, noBacklog: noBacklog, stateChanges: stateChanges, interval: interval, jsonOut: jsonOut})
	case "task.waits":
		since, _ := cmd.Flags().GetString("since")
		source, _ := cmd.Flags().GetString("source")
		author, _ := cmd.Flags().GetString("author")
		return a.taskWaitsTyped(since, source, author, jsonOut)
	case "task.open", "task.working", "task.done", "task.queue":
		note, _ := cmd.Flags().GetString("note")
		requestID, _ := cmd.Flags().GetString("request-id")
		return a.taskTyped(strings.TrimPrefix(handler, "task."), args[0], "", "", false, false, false, "", false, 0, note, false, false, requestID, "", jsonOut, taskOrigin{}, outgoing{})
	case "effect.list":
		state, _ := cmd.Flags().GetString("state")
		task, _ := cmd.Flags().GetString("task")
		limit, _ := cmd.Flags().GetInt("limit")
		cursor, _ := cmd.Flags().GetString("cursor")
		return a.effectTyped("list", "", state, task, limit, cursor, "", false, "", jsonOut)
	case "effect.inspect":
		return a.effectTyped("inspect", args[0], "", "", 0, "", "", false, "", jsonOut)
	case "effect.retry":
		reason, _ := cmd.Flags().GetString("reason")
		confirm, _ := cmd.Flags().GetBool("confirm-duplicate-risk")
		requestID, _ := cmd.Flags().GetString("request-id")
		return a.effectTyped("retry", args[0], "", "", 0, "", reason, confirm, requestID, jsonOut)
	case "file.show":
		return a.fileShowTyped(args[0], jsonOut)
	case "file.get":
		output, _ := cmd.Flags().GetString("output")
		force, _ := cmd.Flags().GetBool("force")
		requestID, _ := cmd.Flags().GetString("request-id")
		return a.fileGetTyped(args[0], output, force, requestID, jsonOut)
	case "slack.history", "slack.thread", "slack.send", "slack.edit", "slack.delete", "slack.react", "slack.unreact":
		return a.slackTyped(strings.TrimPrefix(handler, "slack."), cmd, args)
	case "slack.file":
		channel, _ := cmd.Flags().GetString("channel")
		thread, _ := cmd.Flags().GetString("thread")
		files, _ := cmd.Flags().GetStringArray("file")
		comment, _ := cmd.Flags().GetString("comment")
		task, _ := cmd.Flags().GetString("task")
		requestID, _ := cmd.Flags().GetString("request-id")
		return a.slackFileTyped(channel, thread, files, comment, task, requestID, jsonOut, outgoingFlags(cmd))
	default:
		return fmt.Errorf("unbound typed Cobra handler %q", handler)
	}
}

func expectedArgs(handler string) int {
	switch handler {
	case "config.set", "config.secret.set", "slack.react", "slack.unreact":
		if handler == "slack.react" || handler == "slack.unreact" {
			return 2
		}
		if handler == "config.set" {
			return 2
		}
		return 1
	case "task.show", "task.context", "task.update", "task.open", "task.working", "task.done", "task.queue", "task.reply", "slack.thread", "slack.edit", "slack.delete", "effect.inspect", "effect.retry", "file.show", "file.get":
		return 1
	default:
		return 0
	}
}

var cobraLeafSpecs = []cobraLeafSpec{
	{[]string{"config", "show"}, "Show the staged configuration with credentials redacted.", "cue config show [--json]", true, "", "config.show", []flagSpec{boolFlag("json", "Render the configuration as JSON.")}, nil},
	{[]string{"config", "set"}, "Stage one validated non-secret configuration value.", "cue config set KEY VALUE [--json]", false, "", "config.set", []flagSpec{boolFlag("json", "Render the configuration as JSON.")}, nil},
	{[]string{"config", "secret", "set"}, "Store a Slack credential from stdin or a controlling TTY.", "cue config secret set (slack_app_token|slack_bot_token) [--stdin]", false, "", "config.secret.set", []flagSpec{boolFlag("stdin", "Read the credential from non-terminal standard input.")}, nil},
	{[]string{"gateway", "run"}, "Run the foreground local gateway.", "cue gateway run", false, "", "gateway.run", nil, nil},
	{[]string{"gateway", "reload"}, "Validate and atomically activate staged configuration.", "cue gateway reload [--request-id ID] [--json]", false, "config_reload", "gateway.reload", []flagSpec{stringFlag("request-id", "Durable mutation request ID."), boolFlag("json", "Render the result as JSON.")}, nil},
	{[]string{"gateway", "status"}, "Show local gateway status.", "cue gateway status [--json]", true, protocol.CapabilityStatus, "gateway.status", []flagSpec{boolFlag("json", "Render the status as JSON.")}, nil},
	{[]string{"task", "create"}, "Create a local task, optionally from a named source.", "cue task create (--text TEXT|--text-file PATH|--stdin|--title TEXT [--notes TEXT]) [--state open|queued] [--source NAME [--key KEY] [--url URL] [--reply-slack CHANNEL:THREAD_TS | --reply-via NAME]] [--request-id ID] [--json]", false, "local_tasks", "task.create", append(textFlags(), stringFlag("source", "Name of the feeder creating the task: 1-32 of a-z, 0-9, '-'; not local or slack."), stringFlag("key", "External key; a task with the same --source and --key is returned instead of creating another."), stringFlag("url", "http or https link to the item the task came from."), stringFlag("reply-slack", "Slack thread for task reply, as CHANNEL:THREAD_TS (the thread root's timestamp)."), stringFlag("reply-via", "Reply adapter for task reply, as configured in [reply_adapters.NAME]; not with --reply-slack."), stringFlag("state", "State of the new task: open (the default) or queued."), stringFlag("title", "One-line task title; the task text instead of --text, --text-file, or --stdin."), stringFlag("notes", "Details stored after the title and a blank line; requires --title.")), nil},
	{[]string{"task", "list"}, "List durable tasks.", "cue task list [--state queued|open|working|done|--all] [--limit N] [--cursor TASK_ID] [--json]", true, "local_tasks", "task.list", []flagSpec{stringFlag("state", "Filter by queued, open, working, or done state."), boolFlag("all", "Include queued and completed tasks."), intFlag("limit", "Maximum number of tasks."), stringFlag("cursor", "Resume after this task ID."), boolFlag("json", "Render the list as JSON.")}, nil},
	{[]string{"task", "show"}, "Show current durable task state.", "cue task show TASK [--json]", true, "local_tasks", "task.show", []flagSpec{boolFlag("json", "Render the task as JSON.")}, nil},
	{[]string{"task", "context"}, "Show durable task state with one bounded live Slack thread page.", "cue task context TASK [--thread-limit N] [--json]", true, protocol.CapabilityTaskContext, "task.context", []flagSpec{intFlag("thread-limit", "Maximum live thread messages (default 20; maximum 100)."), boolFlag("json", "Render the context as JSON.")}, nil},
	{[]string{"task", "watch"}, "Stream task events to stdout, one line each, until interrupted.", "cue task watch [--since CURSOR|--cursor-file PATH] [--no-backlog] [--state-changes] [--interval DURATION] [--json]", true, protocol.CapabilityTaskChanges, "task.watch", []flagSpec{stringFlag("since", "Resume after this change cursor."), stringFlag("cursor-file", "Absolute path that stores the cursor; read at start and replaced after each event."), boolFlag("no-backlog", "Without a cursor, skip currently open tasks and stream only new changes."), boolFlag("state-changes", "Also emit transitions to working and done."), stringFlag("interval", "Gateway poll interval (default 1s; 100ms to 10s)."), boolFlag("json", "Emit one JSON object per line.")}, nil},
	{[]string{"task", "update"}, "Replace a task's text.", "cue task update TASK (--text TEXT|--text-file PATH|--stdin) [--request-id ID] [--json]", false, "local_tasks", "task.update", textFlags(), nil},
	{[]string{"task", "open"}, "Move a task to open.", "cue task open TASK [--note TEXT] [--request-id ID] [--json]", false, "local_tasks", "task.open", transitionFlags(), nil},
	{[]string{"task", "queue"}, "Move a task to queued, so it waits without waking task watch.", "cue task queue TASK [--note TEXT] [--request-id ID] [--json]", false, protocol.CapabilityTaskQueued, "task.queue", transitionFlags(), nil},
	{[]string{"task", "working"}, "Move a task to working.", "cue task working TASK [--note TEXT] [--request-id ID] [--json]", false, "local_tasks", "task.working", transitionFlags(), nil},
	{[]string{"task", "done"}, "Move a task to done.", "cue task done TASK [--note TEXT] [--request-id ID] [--json]", false, "local_tasks", "task.done", transitionFlags(), nil},
	{[]string{"task", "reply"}, "Reply to a Slack task, optionally completing it after confirmation.", "cue task reply TASK (--text TEXT|--text-file PATH|--stdin) [--done] [--unfurl] [--raw] [--dry-run] [--request-id ID] [--json]", false, protocol.CapabilityTaskReply, "task.reply", append(textFlags(), boolFlag("done", "Complete only after Slack confirms the reply."), boolFlag("unfurl", "Let Slack unfurl link and media previews; by default Cue posts with unfurl_links=false and unfurl_media=false."), rawFlag(), dryRunFlag()), nil},
	{[]string{"task", "waits"}, "Show how long recent tasks waited to be read, answered, and done.", "cue task waits [--since DURATION] [--source NAME] [--author USER_ID] [--json]", true, protocol.CapabilityTaskWaits, "task.waits", []flagSpec{stringFlag("since", "How far back to look, such as 24h, 90m, or 7d (default 24h; at most 90d)."), stringFlag("source", "Only tasks from this source: slack, local, or a feeder name. By default every source but plain local tasks."), stringFlag("author", "Only Slack tasks from this user ID."), boolFlag("json", "Render the report as JSON.")}, nil},
	{[]string{"slack", "history"}, "Read a page of recent messages from a Slack channel.", "cue slack history [--channel CHANNEL] [--limit N] [--cursor CURSOR] [--json]", true, protocol.CapabilitySlackPagination, "slack.history", []flagSpec{channelFlag(), intFlag("limit", "Maximum messages to return (default and maximum: 50)."), stringFlag("cursor", "Opaque Slack cursor from the prior page."), boolFlag("json", "Render messages as JSON.")}, nil},
	{[]string{"slack", "thread"}, "Read a page of a Slack message thread.", "cue slack thread THREAD_TS [--channel CHANNEL|--task TASK] [--limit N] [--cursor CURSOR] [--json]", true, protocol.CapabilitySlackPagination, "slack.thread", []flagSpec{channelFlag(), stringFlag("task", "Slack task whose channel to read."), intFlag("limit", "Maximum messages to return (default and maximum: 50)."), stringFlag("cursor", "Opaque Slack cursor from the prior page."), boolFlag("json", "Render messages as JSON.")}, nil},
	{[]string{"slack", "send"}, "Send a Slack message or threaded reply.", "cue slack send [--channel CHANNEL] [--thread THREAD_TS] (--text TEXT|--text-file PATH|--stdin) [--unfurl | --file PATH ...] [--task TASK] [--raw] [--dry-run] [--request-id ID] [--json]", false, "slack_effects", "slack.send", append(textFlags(), channelFlag(), stringFlag("thread", "Reply thread timestamp."), stringFlag("task", "Related durable task; also the default channel."), repeatStringFlag("file", "Regular file to upload; repeatable."), boolFlag("unfurl", "Let Slack unfurl link and media previews; by default Cue posts with unfurl_links=false and unfurl_media=false. Not with --file."), rawFlag(), dryRunFlag()), nil},
	{[]string{"slack", "file"}, "Upload a file to a Slack channel or thread.", "cue slack file [--channel CHANNEL] [--thread THREAD_TS] --file PATH [--comment TEXT] [--task TASK] [--raw] [--request-id ID] [--json]", false, protocol.CapabilityFileTransfer, "slack.file", []flagSpec{channelFlag(), stringFlag("thread", "Reply thread timestamp."), repeatStringFlag("file", "Regular file to upload."), stringFlag("comment", "Optional file comment."), stringFlag("task", "Related durable task; also the default channel."), rawFlag(), stringFlag("request-id", "Durable mutation request ID."), boolFlag("json", "Render the result as JSON.")}, []string{"file"}},
	{[]string{"slack", "edit"}, "Replace a Slack message's text.", "cue slack edit MESSAGE_TS [--channel CHANNEL] (--text TEXT|--text-file PATH|--stdin) [--task TASK] [--raw] [--dry-run] [--request-id ID] [--json]", false, "slack_effects", "slack.edit", append(textFlags(), channelFlag(), stringFlag("task", "Related durable task; also the default channel."), rawFlag(), dryRunFlag()), nil},
	{[]string{"slack", "delete"}, "Delete a Slack message with an audit reason.", "cue slack delete MESSAGE_TS --reason TEXT [--channel CHANNEL] [--task TASK] [--request-id ID] [--json]", false, "slack_effects", "slack.delete", []flagSpec{channelFlag(), stringFlag("reason", "Required audit reason."), stringFlag("task", "Related durable task; also the default channel."), stringFlag("request-id", "Durable mutation request ID."), boolFlag("json", "Render the result as JSON.")}, []string{"reason"}},
	{[]string{"slack", "react"}, "Add a reaction to a Slack message.", "cue slack react MESSAGE_TS EMOJI [--channel CHANNEL] [--task TASK] [--request-id ID] [--json]", false, "slack_effects", "slack.react", taskMutationFlags(), nil},
	{[]string{"slack", "unreact"}, "Remove a reaction from a Slack message.", "cue slack unreact MESSAGE_TS EMOJI [--channel CHANNEL] [--task TASK] [--request-id ID] [--json]", false, "slack_effects", "slack.unreact", taskMutationFlags(), nil},
	{[]string{"effect", "list"}, "List durable Slack effects.", "cue effect list [--state STATE] [--task TASK] [--limit N] [--cursor EFFECT_ID] [--json]", true, "slack_effects", "effect.list", []flagSpec{stringFlag("state", "Filter by effect state."), stringFlag("task", "Filter by related task."), intFlag("limit", "Maximum number of effects."), stringFlag("cursor", "Resume after this effect ID."), boolFlag("json", "Render effects as JSON.")}, nil},
	{[]string{"effect", "inspect"}, "Inspect durable effect evidence.", "cue effect inspect EFFECT [--json]", true, "slack_effects", "effect.inspect", []flagSpec{boolFlag("json", "Render effect evidence as JSON.")}, nil},
	{[]string{"effect", "retry"}, "Create a successor for a failed or explicitly confirmed risky effect.", "cue effect retry EFFECT --reason TEXT [--confirm-duplicate-risk] [--request-id ID] [--json]", false, "slack_effects", "effect.retry", []flagSpec{stringFlag("reason", "Required retry reason."), boolFlag("confirm-duplicate-risk", "Acknowledge duplicate risk for ambiguous effects."), stringFlag("request-id", "Durable mutation request ID."), boolFlag("json", "Render the result as JSON.")}, []string{"reason"}},
	{[]string{"file", "show"}, "Show admitted Slack file metadata; use file get for bytes.", "cue file show FILE [--json]", true, "slack_source_metadata", "file.show", []flagSpec{boolFlag("json", "Render metadata as JSON.")}, nil},
	{[]string{"file", "get"}, "Retrieve an admitted Slack file to a safe destination.", "cue file get FILE [--output PATH] [--force] [--request-id ID] [--json]", false, protocol.CapabilityFileTransfer, "file.get", []flagSpec{stringFlag("output", "Absolute destination path."), boolFlag("force", "Replace an existing regular destination file."), stringFlag("request-id", "Durable mutation request ID."), boolFlag("json", "Render the result as JSON.")}, nil},
}

func textFlags() []flagSpec {
	return []flagSpec{stringFlag("text", "Literal message text; backslash-n is not decoded."), stringFlag("text-file", "Regular file containing exact message text."), boolFlag("stdin", "Read complete exact message text from standard input."), stringFlag("request-id", "Durable mutation request ID."), boolFlag("json", "Render the result as JSON.")}
}
func rawFlag() flagSpec {
	return boolFlag("raw", "Send the text exactly as given, skipping the [formatting] rules (such as linking #1234 to its pull request).")
}
func dryRunFlag() flagSpec {
	return boolFlag("dry-run", "Print the formatted text that would be sent, and send nothing.")
}

// outgoingFlags reads --raw and --dry-run where a leaf defines them.
func outgoingFlags(cmd *cobra.Command) outgoing {
	var o outgoing
	if cmd.Flags().Lookup("raw") != nil {
		o.raw, _ = cmd.Flags().GetBool("raw")
	}
	if cmd.Flags().Lookup("dry-run") != nil {
		o.dryRun, _ = cmd.Flags().GetBool("dry-run")
	}
	return o
}

func transitionFlags() []flagSpec {
	return []flagSpec{stringFlag("note", "Transition audit note."), stringFlag("request-id", "Durable mutation request ID."), boolFlag("json", "Render the result as JSON.")}
}
func taskMutationFlags() []flagSpec {
	return []flagSpec{channelFlag(), stringFlag("task", "Related durable task; also the default channel."), stringFlag("request-id", "Durable mutation request ID."), boolFlag("json", "Render the result as JSON.")}
}
func channelFlag() flagSpec {
	return stringFlag("channel", "Slack channel ID (C... or G...). Defaults to the --task channel; required otherwise.")
}
