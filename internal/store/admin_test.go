package store

import "testing"

// A paused standup must stay reachable and re-enablable. Before EnableStandup
// existed, DeleteStandup was a one-way door: StandupByName filters enabled=1, so
// the only way back was editing the database by hand.
func TestStandupPauseAndEnable(t *testing.T) {
	s := newTestStore(t)
	d, _ := s.CreateDelegator("hems", "org", 1, "@admin")
	if _, err := s.CreateStandup("hems-daily", d.ID, "-100", "09:00", "Indian/Maldives", "@admin"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.DeleteStandup("hems-daily", "@admin"); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if _, err := s.StandupByName("hems-daily"); err != ErrNotFound {
		t.Fatalf("paused standup should be hidden from the scheduler lookup, got %v", err)
	}
	su, err := s.StandupByNameAny("hems-daily")
	if err != nil || su.Enabled {
		t.Fatalf("any-lookup should find it disabled: %v %+v", err, su)
	}
	if all, _ := s.ListAllStandups(""); len(all) != 1 {
		t.Fatalf("ListAllStandups should include paused, got %d", len(all))
	}
	if live, _ := s.ListStandups(""); len(live) != 0 {
		t.Fatalf("ListStandups should exclude paused, got %d", len(live))
	}
	if err := s.EnableStandup("hems-daily", "@admin"); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if _, err := s.StandupByName("hems-daily"); err != nil {
		t.Fatalf("enabled standup should be visible again: %v", err)
	}
	if err := s.EnableStandup("hems-daily", "@admin"); err == nil {
		t.Fatal("enabling an already-enabled standup should error")
	}
}

func TestUpdateStandupValidates(t *testing.T) {
	s := newTestStore(t)
	d, _ := s.CreateDelegator("hems", "org", 1, "@admin")
	if _, err := s.CreateStandup("hems-daily", d.ID, "-100", "09:00", "Indian/Maldives", "@admin"); err != nil {
		t.Fatalf("create: %v", err)
	}
	tests := []struct {
		name, field, value string
		wantErr            bool
	}{
		{"good time", "time", "07:30", false},
		{"24h rollover rejected", "time", "24:00", true},
		{"non-time rejected", "time", "half past nine", true},
		{"good timezone", "timezone", "Asia/Colombo", false},
		{"bogus timezone rejected", "timezone", "Mars/Olympus", true},
		{"good group", "group", "-4777377915", false},
		{"empty group rejected", "group", "", true},
		{"unknown field rejected", "colour", "blue", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := s.UpdateStandup("hems-daily", tc.field, tc.value, "@admin")
			if tc.wantErr && err == nil {
				t.Fatalf("want error for %s=%q", tc.field, tc.value)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %s=%q: %v", tc.field, tc.value, err)
			}
		})
	}
	su, _ := s.StandupByNameAny("hems-daily")
	if su.ScheduleTime != "07:30" || su.Timezone != "Asia/Colombo" {
		t.Fatalf("valid edits not persisted: %+v", su)
	}
}

func TestTaskAdminOps(t *testing.T) {
	s := newTestStore(t)
	d, _ := s.CreateDelegator("hems", "org", 1, "@admin")
	alice, _ := s.AddStaff(d.ID, "@alice", "alice", "staff", 5, "@admin")
	bob, _ := s.AddStaff(d.ID, "@bob", "bob", "staff", 5, "@admin")
	task, err := s.AddTask(d.ID, "Ship the thing", PriorityHigh, "@admin")
	if err != nil || task == nil {
		t.Fatalf("add: %v", err)
	}

	// TaskRef resolves by id and by title.
	if got, err := s.TaskRef(d.ID, task.ID); err != nil || got.ID != task.ID {
		t.Fatalf("ref by id: %v", err)
	}
	if got, err := s.TaskRef(d.ID, "ship the THING"); err != nil || got.ID != task.ID {
		t.Fatalf("ref by title should be case and space insensitive: %v", err)
	}
	if _, err := s.TaskRef(d.ID, "nothing like this"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}

	// ReassignTask overrides regardless of current holder, unlike AssignTask.
	if _, err := s.AssignTask(task.ID, alice.ID, "@admin"); err != nil {
		t.Fatalf("assign: %v", err)
	}
	if _, err := s.AssignTask(task.ID, bob.ID, "@admin"); err == nil {
		t.Fatal("AssignTask should refuse an already-claimed task")
	}
	if _, err := s.ReassignTask(task.ID, bob.ID, "@admin"); err != nil {
		t.Fatalf("reassign: %v", err)
	}
	got, _ := s.TaskByID(task.ID)
	if got.AssignedStaff != bob.ID || got.Status != StatusAssigned {
		t.Fatalf("reassign not applied: %+v", got)
	}

	// SetTaskStatus validates.
	if err := s.SetTaskStatus(task.ID, "sideways", "@admin"); err == nil {
		t.Fatal("expected invalid-status error")
	}
	if err := s.SetTaskStatus(task.ID, StatusBlocked, "@admin"); err != nil {
		t.Fatalf("status: %v", err)
	}
	if err := s.SetTaskStatus("no-such-id", StatusDone, "@admin"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound for missing task, got %v", err)
	}

	// ListTasks sees everything; AvailableTasks only the unassigned pool.
	if all, _ := s.ListTasks(d.ID, 50); len(all) != 1 {
		t.Fatalf("ListTasks want 1, got %d", len(all))
	}
	if avail, _ := s.AvailableTasks(d.ID, 50); len(avail) != 0 {
		t.Fatalf("blocked task should not be in the available pool, got %d", len(avail))
	}
}

func TestSetDelegatorGitHub(t *testing.T) {
	s := newTestStore(t)
	if _, err := s.CreateLocalDelegator("hems", "@admin"); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.SetDelegatorGitHub("hems", "Zouriel", 4, "@admin"); err != nil {
		t.Fatalf("link: %v", err)
	}
	d, _ := s.DelegatorByName("hems")
	if !d.HasGitHub() || d.GithubOwner != "Zouriel" || d.GithubProjectNumber != 4 {
		t.Fatalf("link not applied: %+v", d)
	}
	if err := s.SetDelegatorGitHub("hems", "Zouriel", 0, "@admin"); err == nil {
		t.Fatal("expected error for non-positive project number")
	}
	if err := s.SetDelegatorGitHub("hems", "", 0, "@admin"); err != nil {
		t.Fatalf("unlink: %v", err)
	}
	d, _ = s.DelegatorByName("hems")
	if d.HasGitHub() || !d.LocalOnly {
		t.Fatalf("unlink not applied: %+v", d)
	}
}

// The console polls Digest to decide whether to refetch, so it must move on every
// kind of mutation and stay put when nothing happens.
func TestDigestTracksChanges(t *testing.T) {
	s := newTestStore(t)
	seen := map[string]string{}
	mustChange := func(label string) {
		t.Helper()
		got, err := s.Digest()
		if err != nil {
			t.Fatalf("%s: digest: %v", label, err)
		}
		for prev, when := range seen {
			if got == prev {
				t.Fatalf("%s: digest unchanged since %s (%s)", label, when, got)
			}
		}
		seen[got] = label
	}
	mustChange("empty")
	d, _ := s.CreateDelegator("hems", "org", 1, "@admin")
	mustChange("delegator created")
	s.AddStaff(d.ID, "@alice", "alice", "staff", 5, "@admin")
	mustChange("staff added")
	task, _ := s.AddTask(d.ID, "Ship it", PriorityHigh, "@admin")
	mustChange("task added")
	s.SetTaskStatus(task.ID, StatusBlocked, "@admin")
	mustChange("task status changed")
	su, _ := s.CreateStandup("hems-daily", d.ID, "-100", "09:00", "UTC", "@admin")
	mustChange("standup created")
	s.UpdateStandup("hems-daily", "time", "07:00", "@admin")
	mustChange("standup edited")
	s.DeleteStandup("hems-daily", "@admin")
	mustChange("standup paused")
	s.CreateStandupRun(su.ID, "2026-07-30")
	mustChange("run started")

	// A read must not move it, or the console would refetch forever.
	before, _ := s.Digest()
	_, _ = s.ListTasks(d.ID, 10)
	_, _ = s.ListStaff(d.ID)
	after, _ := s.Digest()
	if before != after {
		t.Fatalf("reads moved the digest: %s -> %s", before, after)
	}
}
