// Package store is the typed data access layer over the zc-team SQLite database:
// models + CRUD for delegators, standup agents, and staff, plus audit logging.
package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Store wraps the database with typed operations.
type Store struct{ db *sql.DB }

func New(db *sql.DB) *Store { return &Store{db: db} }

// NewID returns a short random hex id used as a primary key.
func NewID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func now() time.Time { return time.Now().UTC() }

// --- models ------------------------------------------------------------------

type Delegator struct {
	ID                  string
	Name                string
	GithubOwner         string
	GithubProjectNumber int
	GithubProjectID     string
	LocalOnly           bool
	CreatedBy           string
	CreatedAt           time.Time
	UpdatedAt           time.Time
	IsActive            bool
}

func (d *Delegator) HasGitHub() bool {
	return d != nil && !d.LocalOnly && strings.TrimSpace(d.GithubOwner) != "" && d.GithubProjectNumber > 0
}

type Standup struct {
	ID            string
	Name          string
	DelegatorID   string
	TelegramGroup string
	ScheduleTime  string
	Timezone      string
	Enabled       bool
	CreatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type Staff struct {
	ID               string
	DelegatorID      string
	TelegramUsername string
	TelegramUserID   int64
	GithubUsername   string
	Role             string
	MaxActiveTasks   int
	Active           bool
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// Roles.
const (
	RoleAdmin = "admin"
	RoleLead  = "lead"
	RoleStaff = "staff"
)

func ValidRole(r string) bool {
	switch strings.ToLower(r) {
	case RoleAdmin, RoleLead, RoleStaff:
		return true
	}
	return false
}

var ErrNotFound = errors.New("not found")

// --- audit -------------------------------------------------------------------

// Audit records one action. details may be nil.
func (s *Store) Audit(actor, action, entityType, entityID string, details any) {
	var dj sql.NullString
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			dj = sql.NullString{String: string(b), Valid: true}
		}
	}
	_, _ = s.db.Exec(
		`INSERT INTO audit_logs(id, actor, action, entity_type, entity_id, details_json, created_at) VALUES(?,?,?,?,?,?,?)`,
		NewID(), actor, action, entityType, entityID, dj, now(),
	)
}

// Digest returns a short token that changes whenever any team data changes. It
// is deliberately cheap (counts plus the newest timestamp per table, all indexed
// or trivial aggregates) because the console polls it on a short interval to
// drive live updates, rather than refetching every table to look for a change.
//
// Every mutation path bumps an updated_at, so a stale digest means nothing moved
// — including changes made from Telegram or the CLI, not just the console.
func (s *Store) Digest() (string, error) {
	queries := []string{
		`SELECT COUNT(*), COALESCE(MAX(updated_at),'') FROM delegator_agents`,
		`SELECT COUNT(*), COALESCE(MAX(updated_at),'') FROM standup_agents`,
		`SELECT COUNT(*), COALESCE(MAX(updated_at),'') FROM staff_members`,
		`SELECT COUNT(*), COALESCE(MAX(updated_at),'') FROM task_pool`,
		`SELECT COUNT(*), COALESCE(MAX(COALESCE(completed_at,started_at)),'') FROM standup_runs`,
		`SELECT COUNT(*), COALESCE(MAX(created_at),'') FROM audit_logs`,
	}
	h := sha256.New()
	for _, q := range queries {
		var n int
		var newest string
		if err := s.db.QueryRow(q).Scan(&n, &newest); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%d:%s|", n, newest)
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// --- delegators --------------------------------------------------------------

func (s *Store) CreateDelegator(name, owner string, projectNumber int, createdBy string) (*Delegator, error) {
	return s.createDelegator(name, owner, projectNumber, false, createdBy)
}

func (s *Store) CreateLocalDelegator(name, createdBy string) (*Delegator, error) {
	return s.createDelegator(name, "", 0, true, createdBy)
}

func (s *Store) createDelegator(name, owner string, projectNumber int, localOnly bool, createdBy string) (*Delegator, error) {
	d := &Delegator{
		ID: NewID(), Name: name, GithubOwner: owner, GithubProjectNumber: projectNumber,
		LocalOnly: localOnly, CreatedBy: createdBy, CreatedAt: now(), UpdatedAt: now(), IsActive: true,
	}
	_, err := s.db.Exec(
		`INSERT INTO delegator_agents(id,name,github_owner,github_project_number,created_by,created_at,updated_at,is_active,local_only)
		 VALUES(?,?,?,?,?,?,?,1,?)`,
		d.ID, d.Name, d.GithubOwner, d.GithubProjectNumber, d.CreatedBy, d.CreatedAt, d.UpdatedAt, d.LocalOnly,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("a delegator named %q already exists", name)
		}
		return nil, err
	}
	details := map[string]any{"name": name}
	if localOnly {
		details["local_only"] = true
	} else {
		details["owner"] = owner
		details["project"] = projectNumber
	}
	s.Audit(createdBy, "delegator_created", "delegator", d.ID, details)
	return d, nil
}

func scanDelegator(row interface{ Scan(...any) error }) (*Delegator, error) {
	var d Delegator
	var pid sql.NullString
	if err := row.Scan(&d.ID, &d.Name, &d.GithubOwner, &d.GithubProjectNumber, &pid, &d.LocalOnly, &d.CreatedBy, &d.CreatedAt, &d.UpdatedAt, &d.IsActive); err != nil {
		return nil, err
	}
	d.GithubProjectID = pid.String
	return &d, nil
}

const delegatorCols = `id,name,github_owner,github_project_number,github_project_id,local_only,created_by,created_at,updated_at,is_active`

func (s *Store) DelegatorByName(name string) (*Delegator, error) {
	row := s.db.QueryRow(`SELECT `+delegatorCols+` FROM delegator_agents WHERE name=? AND is_active=1`, name)
	d, err := scanDelegator(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return d, err
}

func (s *Store) ListDelegators() ([]*Delegator, error) {
	rows, err := s.db.Query(`SELECT ` + delegatorCols + ` FROM delegator_agents WHERE is_active=1 ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Delegator
	for rows.Next() {
		d, err := scanDelegator(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SetDelegatorProjectID records the resolved GitHub Project node id (Phase 3).
func (s *Store) SetDelegatorProjectID(id, projectID string) error {
	_, err := s.db.Exec(`UPDATE delegator_agents SET github_project_id=?, updated_at=? WHERE id=?`, projectID, now(), id)
	return err
}

func (s *Store) DeleteDelegator(name, actor string) error {
	d, err := s.DelegatorByName(name)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE delegator_agents SET is_active=0, updated_at=? WHERE id=?`, now(), d.ID); err != nil {
		return err
	}
	s.Audit(actor, "delegator_deleted", "delegator", d.ID, map[string]any{"name": name})
	return nil
}

// --- standups ----------------------------------------------------------------

func (s *Store) CreateStandup(name, delegatorID, group, scheduleTime, timezone, createdBy string) (*Standup, error) {
	st := &Standup{
		ID: NewID(), Name: name, DelegatorID: delegatorID, TelegramGroup: group,
		ScheduleTime: scheduleTime, Timezone: timezone, Enabled: true,
		CreatedBy: createdBy, CreatedAt: now(), UpdatedAt: now(),
	}
	_, err := s.db.Exec(
		`INSERT INTO standup_agents(id,name,delegator_id,telegram_group,schedule_time,timezone,enabled,created_by,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,1,?,?,?)`,
		st.ID, st.Name, st.DelegatorID, st.TelegramGroup, st.ScheduleTime, st.Timezone, st.CreatedBy, st.CreatedAt, st.UpdatedAt,
	)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return nil, fmt.Errorf("a standup named %q already exists", name)
		}
		return nil, err
	}
	s.Audit(createdBy, "standup_created", "standup", st.ID, map[string]any{"name": name, "group": group, "time": scheduleTime})
	return st, nil
}

const standupCols = `id,name,delegator_id,telegram_group,schedule_time,timezone,enabled,created_by,created_at,updated_at`

func scanStandup(row interface{ Scan(...any) error }) (*Standup, error) {
	var st Standup
	if err := row.Scan(&st.ID, &st.Name, &st.DelegatorID, &st.TelegramGroup, &st.ScheduleTime, &st.Timezone, &st.Enabled, &st.CreatedBy, &st.CreatedAt, &st.UpdatedAt); err != nil {
		return nil, err
	}
	return &st, nil
}

// StandupByName returns an enabled standup. Disabled ones are invisible here on
// purpose: the scheduler and the conversational flows must never pick one up.
// Use StandupByNameAny to reach a disabled standup for admin or history.
func (s *Store) StandupByName(name string) (*Standup, error) {
	row := s.db.QueryRow(`SELECT `+standupCols+` FROM standup_agents WHERE name=? AND enabled=1`, name)
	st, err := scanStandup(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return st, err
}

// StandupByNameAny returns a standup whether or not it is enabled. Admin surfaces
// (re-enable, edit) and report history need this: a disabled standup keeps its
// runs and must stay reachable.
func (s *Store) StandupByNameAny(name string) (*Standup, error) {
	row := s.db.QueryRow(`SELECT `+standupCols+` FROM standup_agents WHERE name=?`, name)
	st, err := scanStandup(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return st, err
}

// ListStandups returns enabled standups; pass "" for all delegators.
func (s *Store) ListStandups(delegatorID string) ([]*Standup, error) {
	return s.listStandups(delegatorID, true)
}

// ListAllStandups returns standups including disabled ones, so an admin surface
// can show a paused standup and offer to re-enable it.
func (s *Store) ListAllStandups(delegatorID string) ([]*Standup, error) {
	return s.listStandups(delegatorID, false)
}

func (s *Store) listStandups(delegatorID string, enabledOnly bool) ([]*Standup, error) {
	q := `SELECT ` + standupCols + ` FROM standup_agents`
	args := []any{}
	var where []string
	if enabledOnly {
		where = append(where, `enabled=1`)
	}
	if delegatorID != "" {
		where = append(where, `delegator_id=?`)
		args = append(args, delegatorID)
	}
	if len(where) > 0 {
		q += ` WHERE ` + strings.Join(where, ` AND `)
	}
	q += ` ORDER BY name`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Standup
	for rows.Next() {
		st, err := scanStandup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// DeleteStandup pauses a standup. It is a soft delete: enabled drops to 0 and
// every run stays, so EnableStandup can bring it back with its history intact.
func (s *Store) DeleteStandup(name, actor string) error {
	st, err := s.StandupByName(name)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE standup_agents SET enabled=0, updated_at=? WHERE id=?`, now(), st.ID); err != nil {
		return err
	}
	s.Audit(actor, "standup_deleted", "standup", st.ID, map[string]any{"name": name})
	return nil
}

// EnableStandup reverses DeleteStandup, putting a paused standup back on the
// scheduler. It is the counterpart the command surface was missing: without it a
// deleted standup could only be recovered by editing the database by hand.
func (s *Store) EnableStandup(name, actor string) error {
	st, err := s.StandupByNameAny(name)
	if err != nil {
		return err
	}
	if st.Enabled {
		return fmt.Errorf("standup %q is already enabled", name)
	}
	if _, err := s.db.Exec(`UPDATE standup_agents SET enabled=1, updated_at=? WHERE id=?`, now(), st.ID); err != nil {
		return err
	}
	s.Audit(actor, "standup_enabled", "standup", st.ID, map[string]any{"name": name})
	return nil
}

// ValidScheduleTime reports whether t is a 24-hour "HH:MM" clock time.
func ValidScheduleTime(t string) bool {
	_, err := time.Parse("15:04", strings.TrimSpace(t))
	return err == nil
}

// UpdateStandup edits one field of a standup: "time", "timezone", or "group".
// The time and timezone are validated here rather than at the next tick, so a
// typo fails the edit instead of silently parking the standup in UTC.
func (s *Store) UpdateStandup(name, field, value, actor string) error {
	st, err := s.StandupByNameAny(name)
	if err != nil {
		return err
	}
	value = strings.TrimSpace(value)
	var col string
	switch strings.ToLower(field) {
	case "time", "schedule", "schedule_time":
		if !ValidScheduleTime(value) {
			return fmt.Errorf("time must be HH:MM in 24-hour form, got %q", value)
		}
		col = "schedule_time"
	case "timezone", "tz":
		if _, err := time.LoadLocation(value); err != nil {
			return fmt.Errorf("unknown timezone %q", value)
		}
		col = "timezone"
	case "group", "telegram_group":
		if value == "" {
			return fmt.Errorf("group cannot be empty")
		}
		col = "telegram_group"
	default:
		return fmt.Errorf("field must be time, timezone, or group")
	}
	if _, err := s.db.Exec(`UPDATE standup_agents SET `+col+`=?, updated_at=? WHERE id=?`, value, now(), st.ID); err != nil {
		return err
	}
	s.Audit(actor, "standup_updated", "standup", st.ID, map[string]any{"name": name, "field": col, "value": value})
	return nil
}

// SetDelegatorGitHub points a delegator at a GitHub Project, or clears the link
// when owner is empty (making it local-only again). The resolved project node id
// is dropped so the next sync re-resolves it against the new coordinates.
func (s *Store) SetDelegatorGitHub(name, owner string, projectNumber int, actor string) error {
	d, err := s.DelegatorByName(name)
	if err != nil {
		return err
	}
	local := strings.TrimSpace(owner) == ""
	if !local && projectNumber <= 0 {
		return fmt.Errorf("github project number must be positive")
	}
	if local {
		projectNumber = 0
	}
	if _, err := s.db.Exec(
		`UPDATE delegator_agents SET github_owner=?, github_project_number=?, github_project_id=NULL, local_only=?, updated_at=? WHERE id=?`,
		owner, projectNumber, local, now(), d.ID,
	); err != nil {
		return err
	}
	s.Audit(actor, "delegator_updated", "delegator", d.ID, map[string]any{"name": name, "owner": owner, "project": projectNumber, "local_only": local})
	return nil
}

// --- staff -------------------------------------------------------------------

func normUser(u string) string {
	u = strings.ToLower(strings.TrimSpace(u))
	if strings.HasPrefix(u, "user:") {
		return u
	}
	if !strings.HasPrefix(u, "@") {
		u = "@" + u
	}
	return u
}

func telegramActorID(actor string) (int64, bool) {
	if !strings.HasPrefix(actor, "user:") {
		return 0, false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(actor, "user:"), 10, 64)
	return id, err == nil && id > 0
}

func (s *Store) AddStaff(delegatorID, tgUser, ghUser, role string, limit int, actor string) (*Staff, error) {
	role = strings.ToLower(role)
	if !ValidRole(role) {
		return nil, fmt.Errorf("role must be admin, lead, or staff")
	}
	tgUser = normUser(tgUser)
	// Reactivate if a soft-deleted member with the same handle exists.
	if existing, err := s.StaffByUser(delegatorID, tgUser); err == nil {
		_, err := s.db.Exec(`UPDATE staff_members SET github_username=?, role=?, max_active_tasks=?, active=1, updated_at=? WHERE id=?`,
			ghUser, role, limit, now(), existing.ID)
		if err != nil {
			return nil, err
		}
		existing.GithubUsername, existing.Role, existing.MaxActiveTasks, existing.Active = ghUser, role, limit, true
		s.Audit(actor, "staff_added", "staff", existing.ID, map[string]any{"telegram": tgUser, "github": ghUser, "role": role, "reactivated": true})
		return existing, nil
	}
	st := &Staff{
		ID: NewID(), DelegatorID: delegatorID, TelegramUsername: tgUser, GithubUsername: ghUser,
		Role: role, MaxActiveTasks: limit, Active: true, CreatedAt: now(), UpdatedAt: now(),
	}
	_, err := s.db.Exec(
		`INSERT INTO staff_members(id,delegator_id,telegram_username,github_username,role,max_active_tasks,active,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,1,?,?)`,
		st.ID, st.DelegatorID, st.TelegramUsername, st.GithubUsername, st.Role, st.MaxActiveTasks, st.CreatedAt, st.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.Audit(actor, "staff_added", "staff", st.ID, map[string]any{"telegram": tgUser, "github": ghUser, "role": role})
	return st, nil
}

const staffCols = `id,delegator_id,telegram_username,COALESCE(telegram_user_id,0),github_username,role,max_active_tasks,active,created_at,updated_at`

func scanStaff(row interface{ Scan(...any) error }) (*Staff, error) {
	var st Staff
	if err := row.Scan(&st.ID, &st.DelegatorID, &st.TelegramUsername, &st.TelegramUserID, &st.GithubUsername, &st.Role, &st.MaxActiveTasks, &st.Active, &st.CreatedAt, &st.UpdatedAt); err != nil {
		return nil, err
	}
	return &st, nil
}

func (s *Store) StaffByUser(delegatorID, tgUser string) (*Staff, error) {
	user := normUser(tgUser)
	if id, ok := telegramActorID(user); ok {
		row := s.db.QueryRow(`SELECT `+staffCols+` FROM staff_members WHERE delegator_id=? AND telegram_user_id=? AND active=1`, delegatorID, id)
		st, err := scanStaff(row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return st, err
	}
	row := s.db.QueryRow(`SELECT `+staffCols+` FROM staff_members WHERE delegator_id=? AND lower(telegram_username)=? AND active=1`, delegatorID, user)
	st, err := scanStaff(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return st, err
}

func (s *Store) ListStaff(delegatorID string) ([]*Staff, error) {
	rows, err := s.db.Query(`SELECT `+staffCols+` FROM staff_members WHERE delegator_id=? AND active=1 ORDER BY telegram_username`, delegatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Staff
	for rows.Next() {
		st, err := scanStaff(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

func (s *Store) RemoveStaff(delegatorID, tgUser, actor string) error {
	st, err := s.StaffByUser(delegatorID, tgUser)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE staff_members SET active=0, updated_at=? WHERE id=?`, now(), st.ID); err != nil {
		return err
	}
	s.Audit(actor, "staff_removed", "staff", st.ID, map[string]any{"telegram": st.TelegramUsername})
	return nil
}

func (s *Store) SetStaffRole(delegatorID, tgUser, role, actor string) error {
	role = strings.ToLower(role)
	if !ValidRole(role) {
		return fmt.Errorf("role must be admin, lead, or staff")
	}
	st, err := s.StaffByUser(delegatorID, tgUser)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE staff_members SET role=?, updated_at=? WHERE id=?`, role, now(), st.ID); err != nil {
		return err
	}
	s.Audit(actor, "role_changed", "staff", st.ID, map[string]any{"telegram": st.TelegramUsername, "role": role})
	return nil
}

func (s *Store) SetStaffLimit(delegatorID, tgUser string, limit int, actor string) error {
	st, err := s.StaffByUser(delegatorID, tgUser)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE staff_members SET max_active_tasks=?, updated_at=? WHERE id=?`, limit, now(), st.ID); err != nil {
		return err
	}
	s.Audit(actor, "limit_changed", "staff", st.ID, map[string]any{"telegram": st.TelegramUsername, "limit": limit})
	return nil
}
