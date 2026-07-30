package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zouriel/zcoms-team/internal/store"
)

// handleCommand parses and dispatches a `zc team …` command line. Phase 1 covers
// delegator / standup / staff CRUD. (Conversational Telegram flows and task
// workflows arrive in later phases.)
func handleCommand(s *store.Store, actor, text string) (string, error) {
	f := strings.Fields(strings.TrimSpace(text))
	if len(f) == 0 {
		return helpText(), nil
	}
	switch f[0] {
	case "help", "":
		return helpText(), nil
	case "delegator":
		return handleDelegator(s, actor, f[1:])
	case "standup":
		return handleStandup(s, actor, f[1:])
	case "staff":
		return handleStaff(s, actor, f[1:])
	case "task":
		return handleTask(s, actor, f[1:])
	case "audit":
		return handleAudit(s, f[1:])
	case "json":
		return handleJSON(s, f[1:])
	default:
		return "", fmt.Errorf("unknown command %q (try: help)", f[0])
	}
}

func handleDelegator(s *store.Store, actor string, a []string) (string, error) {
	if len(a) == 0 {
		return "", fmt.Errorf("usage: delegator <create|list|delete>")
	}
	switch a[0] {
	case "create":
		// delegator create <name> [<github_owner> <project_number>]
		if len(a) != 2 && len(a) != 4 {
			return "", fmt.Errorf("usage: delegator create <name> [<github_owner> <project_number>]")
		}
		if len(a) == 2 {
			d, err := s.CreateLocalDelegator(a[1], actor)
			if err != nil {
				return "", err
			}
			return fmt.Sprintf("✅ Delegator %q created (local-only).", d.Name), nil
		}
		num, err := strconv.Atoi(a[3])
		if err != nil {
			return "", fmt.Errorf("project number must be an integer")
		}
		if num <= 0 {
			if strings.EqualFold(a[2], "local") || a[2] == "-" {
				d, err := s.CreateLocalDelegator(a[1], actor)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("✅ Delegator %q created (local-only).", d.Name), nil
			}
			return "", fmt.Errorf("github project number must be positive, or use: delegator create <name>")
		}
		d, err := s.CreateDelegator(a[1], a[2], num, actor)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ Delegator %q created (GitHub %s/#%d).", d.Name, d.GithubOwner, d.GithubProjectNumber), nil
	case "list":
		ds, err := s.ListDelegators()
		if err != nil {
			return "", err
		}
		if len(ds) == 0 {
			return "No delegators yet. Create one: delegator create <name>", nil
		}
		var b strings.Builder
		b.WriteString("Delegators:\n")
		for _, d := range ds {
			if d.HasGitHub() {
				fmt.Fprintf(&b, "  %s → %s/#%d\n", d.Name, d.GithubOwner, d.GithubProjectNumber)
			} else {
				fmt.Fprintf(&b, "  %s → local-only\n", d.Name)
			}
		}
		return b.String(), nil
	case "edit":
		// delegator edit <name> <github_owner> <project#>  |  delegator edit <name> local
		if len(a) == 3 && (strings.EqualFold(a[2], "local") || a[2] == "-") {
			if err := s.SetDelegatorGitHub(a[1], "", 0, actor); err != nil {
				return "", err
			}
			return fmt.Sprintf("✅ Delegator %q is now local-only.", a[1]), nil
		}
		if len(a) != 4 {
			return "", fmt.Errorf("usage: delegator edit <name> <github_owner> <project_number> | delegator edit <name> local")
		}
		num, err := strconv.Atoi(a[3])
		if err != nil {
			return "", fmt.Errorf("project number must be an integer")
		}
		if err := s.SetDelegatorGitHub(a[1], a[2], num, actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ Delegator %q now tracks GitHub %s/#%d.", a[1], a[2], num), nil
	case "delete":
		if len(a) != 2 {
			return "", fmt.Errorf("usage: delegator delete <name>")
		}
		if err := s.DeleteDelegator(a[1], actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("🗑️ Delegator %q deleted.", a[1]), nil
	default:
		return "", fmt.Errorf("usage: delegator <create|list|edit|delete>")
	}
}

func handleStandup(s *store.Store, actor string, a []string) (string, error) {
	if len(a) == 0 {
		return "", fmt.Errorf("usage: standup <create|list|delete>")
	}
	switch a[0] {
	case "create":
		// standup create <name> <delegator> <telegram_group> <time> <timezone>
		if len(a) != 6 {
			return "", fmt.Errorf("usage: standup create <name> <delegator> <telegram_group> <HH:MM> <timezone>")
		}
		del, err := s.DelegatorByName(a[2])
		if err != nil {
			return "", fmt.Errorf("no delegator named %q", a[2])
		}
		su, err := s.CreateStandup(a[1], del.ID, a[3], a[4], a[5], actor)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ Standup %q created → %s at %s (%s), reports to %s.", su.Name, del.Name, su.ScheduleTime, su.Timezone, su.TelegramGroup), nil
	case "list":
		var delID string
		if len(a) == 2 {
			del, err := s.DelegatorByName(a[1])
			if err != nil {
				return "", fmt.Errorf("no delegator named %q", a[1])
			}
			delID = del.ID
		}
		// Paused standups are listed too, marked. Hiding them made a disabled
		// standup look deleted when it is still there with all its history.
		sus, err := s.ListAllStandups(delID)
		if err != nil {
			return "", err
		}
		if len(sus) == 0 {
			return "No standups configured.", nil
		}
		var b strings.Builder
		b.WriteString("Standups:\n")
		for _, su := range sus {
			paused := ""
			if !su.Enabled {
				paused = "  (paused)"
			}
			fmt.Fprintf(&b, "  %s → %s %s (%s)%s\n", su.Name, su.TelegramGroup, su.ScheduleTime, su.Timezone, paused)
		}
		return b.String(), nil
	case "delete", "disable":
		if len(a) != 2 {
			return "", fmt.Errorf("usage: standup %s <name>", a[0])
		}
		if err := s.DeleteStandup(a[1], actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("⏸️ Standup %q paused. Its history is kept; re-enable with: standup enable %s", a[1], a[1]), nil
	case "enable":
		if len(a) != 2 {
			return "", fmt.Errorf("usage: standup enable <name>")
		}
		if err := s.EnableStandup(a[1], actor); err != nil {
			return "", err
		}
		su, err := s.StandupByName(a[1])
		if err != nil {
			return fmt.Sprintf("✅ Standup %q enabled.", a[1]), nil
		}
		return fmt.Sprintf("✅ Standup %q enabled → %s at %s (%s).", su.Name, su.TelegramGroup, su.ScheduleTime, su.Timezone), nil
	case "edit":
		// standup edit <name> <time|timezone|group> <value>
		if len(a) != 4 {
			return "", fmt.Errorf("usage: standup edit <name> <time|timezone|group> <value>")
		}
		if err := s.UpdateStandup(a[1], a[2], a[3], actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ Standup %q %s set to %s.", a[1], strings.ToLower(a[2]), a[3]), nil
	case "report":
		return handleStandupReport(s, a[1:])
	default:
		return "", fmt.Errorf("usage: standup <create|list|enable|disable|edit|delete|report>")
	}
}

// handleStandupReport serves: standup report today|yesterday <agent> | standup
// report <agent> [YYYY-MM-DD].
func handleStandupReport(s *store.Store, a []string) (string, error) {
	if len(a) < 1 {
		return "", fmt.Errorf("usage: standup report <today|yesterday|<agent>> …")
	}
	var agentName, date string
	switch a[0] {
	case "today":
		if len(a) < 2 {
			return "", fmt.Errorf("usage: standup report today <agent>")
		}
		agentName, date = a[1], time.Now().Format("2006-01-02")
	case "yesterday":
		if len(a) < 2 {
			return "", fmt.Errorf("usage: standup report yesterday <agent>")
		}
		agentName, date = a[1], time.Now().AddDate(0, 0, -1).Format("2006-01-02")
	default:
		agentName = a[0]
		if len(a) >= 2 {
			date = a[1]
		} else {
			date = time.Now().Format("2006-01-02")
		}
	}
	// Any-lookup, not the enabled-only one: pausing a standup must not make its
	// past reports unreadable.
	su, err := s.StandupByNameAny(agentName)
	if err != nil {
		return "", fmt.Errorf("no standup named %q", agentName)
	}
	run, err := s.RunOn(su.ID, date)
	if err != nil {
		return fmt.Sprintf("No standup run for %s on %s.", agentName, date), nil
	}
	if run.GroupReport != "" {
		return fmt.Sprintf("(%s, %s)\n\n%s", agentName, date, run.GroupReport), nil
	}
	return fmt.Sprintf("Standup %s on %s: %s (no report yet).", agentName, date, run.Status), nil
}

func handleAudit(s *store.Store, a []string) (string, error) {
	limit := 20
	if len(a) >= 2 && a[0] == "recent" {
		if n, err := strconv.Atoi(a[1]); err == nil {
			limit = n
		}
	}
	entries, err := s.AuditRecent(limit)
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "No audit entries.", nil
	}
	var b strings.Builder
	b.WriteString("Recent activity:\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "  %s  %-18s %s %s  by %s\n",
			e.CreatedAt.Format("01-02 15:04"), e.Action, e.EntityType, e.EntityID, e.Actor)
	}
	return b.String(), nil
}

func handleStaff(s *store.Store, actor string, a []string) (string, error) {
	if len(a) < 2 {
		return "", fmt.Errorf("usage: staff <add|remove|role|limit|list> <delegator> …")
	}
	sub := a[0]
	del, err := s.DelegatorByName(a[1])
	if err != nil {
		return "", fmt.Errorf("no delegator named %q", a[1])
	}
	switch sub {
	case "add":
		// GitHub-backed: staff add <delegator> <telegram> <github> <role> <limit>
		// Local-only:    staff add <delegator> <telegram> <role> <limit>
		var tgUser, ghUser, role, limitText string
		switch {
		case len(a) == 6:
			tgUser, ghUser, role, limitText = a[2], a[3], a[4], a[5]
		case len(a) == 5 && !del.HasGitHub():
			tgUser, role, limitText = a[2], a[3], a[4]
			ghUser = strings.TrimPrefix(tgUser, "@")
		case len(a) == 5:
			return "", fmt.Errorf("usage: staff add <delegator> <@telegram> <github> <role> <limit>")
		default:
			if del.HasGitHub() {
				return "", fmt.Errorf("usage: staff add <delegator> <@telegram> <github> <role> <limit>")
			}
			return "", fmt.Errorf("usage: staff add <delegator> <@telegram> <role> <limit>")
		}
		limit, err := strconv.Atoi(limitText)
		if err != nil || limit < 0 {
			return "", fmt.Errorf("limit must be a non-negative integer")
		}
		st, err := s.AddStaff(del.ID, tgUser, ghUser, role, limit, actor)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ Added %s (%s, role=%s, limit=%d) to %s.", st.TelegramUsername, st.GithubUsername, st.Role, st.MaxActiveTasks, del.Name), nil
	case "remove":
		if len(a) != 3 {
			return "", fmt.Errorf("usage: staff remove <delegator> <@telegram>")
		}
		if err := s.RemoveStaff(del.ID, a[2], actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("🗑️ Removed %s from %s.", a[2], del.Name), nil
	case "role":
		if len(a) != 4 {
			return "", fmt.Errorf("usage: staff role <delegator> <@telegram> <admin|lead|staff>")
		}
		if err := s.SetStaffRole(del.ID, a[2], a[3], actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ %s is now %s in %s.", a[2], strings.ToLower(a[3]), del.Name), nil
	case "limit":
		if len(a) != 4 {
			return "", fmt.Errorf("usage: staff limit <delegator> <@telegram> <n>")
		}
		n, err := strconv.Atoi(a[3])
		if err != nil || n < 0 {
			return "", fmt.Errorf("limit must be a non-negative integer")
		}
		if err := s.SetStaffLimit(del.ID, a[2], n, actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ %s task limit set to %d in %s.", a[2], n, del.Name), nil
	case "list":
		sts, err := s.ListStaff(del.ID)
		if err != nil {
			return "", err
		}
		if len(sts) == 0 {
			return fmt.Sprintf("No staff in %s yet.", del.Name), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Staff in %s:\n", del.Name)
		for _, st := range sts {
			fmt.Fprintf(&b, "  %s (%s) — %s, limit %d\n", st.TelegramUsername, st.GithubUsername, st.Role, st.MaxActiveTasks)
		}
		return b.String(), nil
	default:
		return "", fmt.Errorf("usage: staff <add|remove|role|limit|list> <delegator> …")
	}
}

// handleTask is the single-shot (CLI / owner) task interface. The conversational
// add/new/finish flows are handled by the Engine.
func handleTask(s *store.Store, actor string, a []string) (string, error) {
	if len(a) < 2 {
		return "", fmt.Errorf("usage: task <add|list> <delegator> …")
	}
	del, err := s.DelegatorByName(a[1])
	if err != nil {
		return "", fmt.Errorf("no delegator named %q", a[1])
	}
	switch a[0] {
	case "add":
		// task add <delegator> <priority> <title…>
		if len(a) < 4 {
			return "", fmt.Errorf("usage: task add <delegator> <priority> <title…>")
		}
		pri, ok := store.NormalizePriority(a[2])
		if !ok {
			return "", fmt.Errorf("priority must be critical|high|medium|low (or 1-4)")
		}
		title := strings.Join(a[3:], " ")
		task, err := s.AddTask(del.ID, title, pri, actor)
		if err != nil {
			return "", err
		}
		if task == nil {
			return "(duplicate — skipped)", nil
		}
		return fmt.Sprintf("✅ Added %q at %s priority.", task.Title, pri), nil
	case "list":
		avail, err := s.AvailableTasks(del.ID, 50)
		if err != nil {
			return "", err
		}
		if len(avail) == 0 {
			return fmt.Sprintf("No unassigned tasks in %s.", del.Name), nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Unassigned tasks in %s:\n", del.Name)
		for _, t := range avail {
			fmt.Fprintf(&b, "  [%s] %s\n", t.Priority, t.Title)
		}
		return b.String(), nil
	case "all":
		ts, err := s.ListTasks(del.ID, 200)
		if err != nil {
			return "", err
		}
		if len(ts) == 0 {
			return fmt.Sprintf("No tasks in %s.", del.Name), nil
		}
		handle := map[string]string{}
		if sts, err := s.ListStaff(del.ID); err == nil {
			for _, st := range sts {
				handle[st.ID] = st.TelegramUsername
			}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Tasks in %s:\n", del.Name)
		for _, t := range ts {
			who := ""
			if t.AssignedStaff != "" {
				who = "  " + handle[t.AssignedStaff]
			}
			fmt.Fprintf(&b, "  [%s/%s] %s%s\n", t.Priority, t.Status, t.Title, who)
		}
		return b.String(), nil
	case "status":
		// task status <delegator> <status> <id|title…>
		if len(a) < 4 {
			return "", fmt.Errorf("usage: task status <delegator> <unassigned|assigned|blocked|review|done> <id|title…>")
		}
		if !store.ValidStatus(a[2]) {
			return "", fmt.Errorf("status must be unassigned, assigned, blocked, review, or done")
		}
		t, err := s.TaskRef(del.ID, strings.Join(a[3:], " "))
		if err != nil {
			return "", fmt.Errorf("no task %q in %s", strings.Join(a[3:], " "), del.Name)
		}
		if err := s.SetTaskStatus(t.ID, a[2], actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ %q is now %s.", t.Title, strings.ToLower(a[2])), nil
	case "assign":
		// task assign <delegator> <@telegram> <id|title…>
		if len(a) < 4 {
			return "", fmt.Errorf("usage: task assign <delegator> <@telegram> <id|title…>")
		}
		st, err := s.StaffByUser(del.ID, a[2])
		if err != nil {
			return "", fmt.Errorf("no staff member %s in %s", a[2], del.Name)
		}
		t, err := s.TaskRef(del.ID, strings.Join(a[3:], " "))
		if err != nil {
			return "", fmt.Errorf("no task %q in %s", strings.Join(a[3:], " "), del.Name)
		}
		if _, err := s.ReassignTask(t.ID, st.ID, actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ %q assigned to %s.", t.Title, st.TelegramUsername), nil
	case "unassign":
		// task unassign <delegator> <id|title…>
		if len(a) < 3 {
			return "", fmt.Errorf("usage: task unassign <delegator> <id|title…>")
		}
		t, err := s.TaskRef(del.ID, strings.Join(a[2:], " "))
		if err != nil {
			return "", fmt.Errorf("no task %q in %s", strings.Join(a[2:], " "), del.Name)
		}
		// UnassignTask clears the assignee and the status together, but it only
		// matches an in-flight task. A task with no assignee (or already done)
		// falls back to a plain status reset.
		if t.AssignedStaff != "" {
			if _, err := s.UnassignTask(t.ID, t.AssignedStaff, actor); err == nil {
				return fmt.Sprintf("✅ %q returned to the pool.", t.Title), nil
			}
		}
		if err := s.SetTaskStatus(t.ID, store.StatusUnassigned, actor); err != nil {
			return "", err
		}
		return fmt.Sprintf("✅ %q returned to the pool.", t.Title), nil
	default:
		return "", fmt.Errorf("usage: task <add|list|all|status|assign|unassign> <delegator> …")
	}
}

func helpText() string {
	return strings.Join([]string{
		"zc-team commands:",
		"  delegator create <name> [<github_owner> <project#>]",
		"  delegator list | delegator edit <name> <owner> <project#>|local | delegator delete <name>",
		"  standup create <name> <delegator> <@group> <HH:MM> <timezone>",
		"  standup list [delegator] | standup enable|disable <name>",
		"  standup edit <name> <time|timezone|group> <value>",
		"  staff add <delegator> <@telegram> [<github>] <role> <limit>",
		"  staff remove|role|limit|list <delegator> …",
		"  add task | new task | finish task | give up   (conversational)",
		"  task add <delegator> <priority> <title…> | task list|all <delegator>",
		"  task status <delegator> <status> <id|title…>",
		"  task assign <delegator> <@telegram> <id|title…> | task unassign <delegator> <id|title…>",
		"  standup report <today|yesterday|<agent>> [date] [agent]",
		"  audit recent [n]",
		jsonListHint(),
	}, "\n")
}
