package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Zouriel/zcoms-team/internal/store"
)

// The `json …` verb family is the machine-readable read surface. The rest of the
// command set answers in human text because it is driven from Telegram and the
// CLI; the console needs stable field names instead, so every read it makes goes
// through here. Writes keep using the human verbs, whose replies the console
// shows verbatim (the same split zcoms-commerce uses).
//
// These are separate DTOs rather than the store models because the models carry
// sql.NullTime, which marshals to {"Time":…,"Valid":…} and would leak database
// plumbing into the UI.

type delegatorJSON struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Owner     string `json:"github_owner,omitempty"`
	Project   int    `json:"github_project_number,omitempty"`
	ProjectID string `json:"github_project_id,omitempty"`
	LocalOnly bool   `json:"local_only"`
	HasGitHub bool   `json:"has_github"`
	CreatedBy string `json:"created_by"`
	CreatedAt string `json:"created_at"`
}

type standupJSON struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Delegator string `json:"delegator"`
	Group     string `json:"telegram_group"`
	Time      string `json:"schedule_time"`
	Timezone  string `json:"timezone"`
	Enabled   bool   `json:"enabled"`
	NextRun   string `json:"next_run,omitempty"`
	CreatedBy string `json:"created_by"`
}

type staffJSON struct {
	ID          string `json:"id"`
	Delegator   string `json:"delegator"`
	Telegram    string `json:"telegram_username"`
	TelegramID  int64  `json:"telegram_user_id,omitempty"`
	GitHub      string `json:"github_username,omitempty"`
	Role        string `json:"role"`
	MaxActive   int    `json:"max_active_tasks"`
	ActiveTasks int    `json:"active_tasks"`
}

type taskJSON struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Priority   string `json:"priority"`
	Status     string `json:"status"`
	AssignedTo string `json:"assigned_to,omitempty"`
	GithubItem string `json:"github_item_id,omitempty"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  string `json:"created_at"`
}

type runJSON struct {
	ID          string `json:"id"`
	Date        string `json:"run_date"`
	Status      string `json:"status"`
	StartedAt   string `json:"started_at"`
	CompletedAt string `json:"completed_at,omitempty"`
	Report      string `json:"group_report,omitempty"`
	Error       string `json:"error_message,omitempty"`
}

type auditJSON struct {
	Actor     string `json:"actor"`
	Action    string `json:"action"`
	Entity    string `json:"entity_type"`
	EntityID  string `json:"entity_id"`
	CreatedAt string `json:"created_at"`
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// dateOnly normalizes a run_date to YYYY-MM-DD. The column is a DATE, but the
// driver hands it back as a full timestamp, which would leak "2026-07-30T00:00:00Z"
// into the UI for what is only ever a calendar day.
func dateOnly(s string) string {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.Format("2006-01-02")
	}
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}

// handleJSON serves the console's read surface. Every branch marshals to a JSON
// document; errors stay as Go errors so the socket layer reports them normally.
func handleJSON(s *store.Store, a []string) (string, error) {
	if len(a) == 0 {
		return "", fmt.Errorf("usage: json <digest|overview|delegators|standups|staff|tasks|runs|audit> …")
	}
	switch a[0] {
	case "digest":
		// The console's live-update poll. Kept tiny on purpose.
		v, err := s.Digest()
		if err != nil {
			return "", err
		}
		return marshal(map[string]string{"version": v})
	case "overview":
		return jsonOverview(s)
	case "delegators":
		ds, err := s.ListDelegators()
		if err != nil {
			return "", err
		}
		return marshal(delegatorsJSON(ds))
	case "standups":
		return jsonStandups(s, a[1:])
	case "staff":
		return jsonStaff(s, a[1:])
	case "tasks":
		return jsonTasks(s, a[1:])
	case "runs":
		return jsonRuns(s, a[1:])
	case "audit":
		limit := 50
		if len(a) >= 2 {
			if n, err := strconv.Atoi(a[1]); err == nil && n > 0 {
				limit = n
			}
		}
		entries, err := s.AuditRecent(limit)
		if err != nil {
			return "", err
		}
		out := make([]auditJSON, 0, len(entries))
		for _, e := range entries {
			out = append(out, auditJSON{Actor: e.Actor, Action: e.Action, Entity: e.EntityType, EntityID: e.EntityID, CreatedAt: stamp(e.CreatedAt)})
		}
		return marshal(out)
	default:
		return "", fmt.Errorf("usage: json <digest|overview|delegators|standups|staff|tasks|runs|audit> …")
	}
}

// jsonOverview is the console's first paint: delegators plus every standup
// (including paused ones) in one round trip.
func jsonOverview(s *store.Store) (string, error) {
	ds, err := s.ListDelegators()
	if err != nil {
		return "", err
	}
	sus, err := s.ListAllStandups("")
	if err != nil {
		return "", err
	}
	return marshal(map[string]any{
		"delegators": delegatorsJSON(ds),
		"standups":   standupsJSON(s, sus),
	})
}

func jsonStandups(s *store.Store, a []string) (string, error) {
	var delID string
	if len(a) >= 1 {
		del, err := s.DelegatorByName(a[0])
		if err != nil {
			return "", fmt.Errorf("no delegator named %q", a[0])
		}
		delID = del.ID
	}
	// Always the full list: the console must be able to see and re-enable a
	// paused standup, which ListStandups hides.
	sus, err := s.ListAllStandups(delID)
	if err != nil {
		return "", err
	}
	return marshal(standupsJSON(s, sus))
}

func jsonStaff(s *store.Store, a []string) (string, error) {
	if len(a) != 1 {
		return "", fmt.Errorf("usage: json staff <delegator>")
	}
	del, err := s.DelegatorByName(a[0])
	if err != nil {
		return "", fmt.Errorf("no delegator named %q", a[0])
	}
	sts, err := s.ListStaff(del.ID)
	if err != nil {
		return "", err
	}
	out := make([]staffJSON, 0, len(sts))
	for _, st := range sts {
		n, _ := s.CountActiveFor(st.ID)
		out = append(out, staffJSON{
			ID: st.ID, Delegator: del.Name, Telegram: st.TelegramUsername, TelegramID: st.TelegramUserID,
			GitHub: st.GithubUsername, Role: st.Role, MaxActive: st.MaxActiveTasks, ActiveTasks: n,
		})
	}
	return marshal(out)
}

func jsonTasks(s *store.Store, a []string) (string, error) {
	if len(a) < 1 {
		return "", fmt.Errorf("usage: json tasks <delegator> [limit]")
	}
	del, err := s.DelegatorByName(a[0])
	if err != nil {
		return "", fmt.Errorf("no delegator named %q", a[0])
	}
	limit := 200
	if len(a) >= 2 {
		if n, err := strconv.Atoi(a[1]); err == nil && n > 0 {
			limit = n
		}
	}
	ts, err := s.ListTasks(del.ID, limit)
	if err != nil {
		return "", err
	}
	// Resolve assignee ids to handles once, so the UI can render names without
	// a second round trip per row.
	handle := map[string]string{}
	if sts, err := s.ListStaff(del.ID); err == nil {
		for _, st := range sts {
			handle[st.ID] = st.TelegramUsername
		}
	}
	out := make([]taskJSON, 0, len(ts))
	for _, t := range ts {
		who := handle[t.AssignedStaff]
		if who == "" {
			who = t.AssignedStaff
		}
		out = append(out, taskJSON{
			ID: t.ID, Title: t.Title, Priority: t.Priority, Status: t.Status, AssignedTo: who,
			GithubItem: t.GithubItemID, CreatedBy: t.CreatedBy, CreatedAt: stamp(t.CreatedAt),
		})
	}
	return marshal(out)
}

func jsonRuns(s *store.Store, a []string) (string, error) {
	if len(a) < 1 {
		return "", fmt.Errorf("usage: json runs <standup> [limit]")
	}
	su, err := s.StandupByNameAny(a[0])
	if err != nil {
		return "", fmt.Errorf("no standup named %q", a[0])
	}
	limit := 30
	if len(a) >= 2 {
		if n, err := strconv.Atoi(a[1]); err == nil && n > 0 {
			limit = n
		}
	}
	runs, err := s.RecentRuns(su.ID, limit)
	if err != nil {
		return "", err
	}
	out := make([]runJSON, 0, len(runs))
	for _, r := range runs {
		rj := runJSON{ID: r.ID, Date: dateOnly(r.RunDate), Status: r.Status, StartedAt: stamp(r.StartedAt), Report: r.GroupReport, Error: r.ErrorMessage}
		if r.CompletedAt.Valid {
			rj.CompletedAt = stamp(r.CompletedAt.Time)
		}
		out = append(out, rj)
	}
	return marshal(out)
}

func delegatorsJSON(ds []*store.Delegator) []delegatorJSON {
	out := make([]delegatorJSON, 0, len(ds))
	for _, d := range ds {
		out = append(out, delegatorJSON{
			ID: d.ID, Name: d.Name, Owner: d.GithubOwner, Project: d.GithubProjectNumber,
			ProjectID: d.GithubProjectID, LocalOnly: d.LocalOnly, HasGitHub: d.HasGitHub(),
			CreatedBy: d.CreatedBy, CreatedAt: stamp(d.CreatedAt),
		})
	}
	return out
}

func standupsJSON(s *store.Store, sus []*store.Standup) []standupJSON {
	name := map[string]string{}
	if ds, err := s.ListDelegators(); err == nil {
		for _, d := range ds {
			name[d.ID] = d.Name
		}
	}
	out := make([]standupJSON, 0, len(sus))
	for _, su := range sus {
		sj := standupJSON{
			ID: su.ID, Name: su.Name, Delegator: name[su.DelegatorID], Group: su.TelegramGroup,
			Time: su.ScheduleTime, Timezone: su.Timezone, Enabled: su.Enabled, CreatedBy: su.CreatedBy,
		}
		// A paused standup has no next run; showing one would imply it still fires.
		if su.Enabled {
			if next, err := nextRun(su.ScheduleTime, su.Timezone, time.Now()); err == nil {
				sj.NextRun = stamp(next)
			}
		}
		out = append(out, sj)
	}
	return out
}

func marshal(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// jsonListHint is used by the human help text to point at the machine surface.
func jsonListHint() string {
	return strings.Join([]string{
		"  json digest | json overview | json delegators | json standups [delegator]",
		"  json staff <delegator> | json tasks <delegator> [limit]",
		"  json runs <standup> [limit] | json audit [n]",
	}, "\n")
}
