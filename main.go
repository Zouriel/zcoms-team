// Command zcoms-team is the zc-team component: team coordination, task
// delegation, GitHub Projects sync, and automated standups. It owns no Telegram
// session — the core daemon does; this is a pure-Go process that persists to
// SQLite and serves commands on team.sock (driven by `zc team …` and, later, the
// bridge forwarding team commands).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	agentclient "github.com/Zouriel/zcoms-agent/client"
	"github.com/Zouriel/zcoms-agent/scheduler"
	"github.com/Zouriel/zcoms-team/internal/db"
	"github.com/Zouriel/zcoms-team/internal/store"
	commsclient "github.com/Zouriel/zcoms/client"
)

func teamSocketPath() string {
	dir, err := commsclient.DefaultAppDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "team.sock")
	}
	return filepath.Join(dir, "team.sock")
}

type cmdRequest struct {
	Text   string           `json:"text"`             // a `zc team …` command line
	Actor  string           `json:"actor,omitempty"`  // who issued it (@username or local user)
	Result *InterviewResult `json:"result,omitempty"` // a standup interview result posted back by errands
}

type cmdResponse struct {
	OK       bool   `json:"ok"`
	Reply    string `json:"reply,omitempty"`
	Continue bool   `json:"continue,omitempty"` // bridge keeps routing this actor here
	Error    string `json:"error,omitempty"`
}

func main() {
	log.SetFlags(log.LstdFlags)
	log.Println("[team] component starting")

	path, err := db.DefaultPath()
	if err != nil {
		log.Fatalf("[team] db path: %v", err)
	}
	d, err := db.Open(path)
	if err != nil {
		log.Fatalf("[team] open db: %v", err)
	}
	defer d.Close()
	log.Println("[team] db ready:", path)

	s := store.New(d)
	e := NewEngine(s, resolveMainUser())

	// Comms client to the daemon (for posting standup reports to Telegram groups).
	// Tolerate the daemon being down — reports just won't post until it's up.
	var client *commsclient.Client
	if c, err := commsclient.NewDefault(); err == nil {
		client = c
	}
	co := NewCoordinator(e, client)

	// Standups register on the shared scheduler primitive instead of a hand-rolled
	// sleep loop. The team runs its own scheduler instance (it is a separate
	// process from the agent); the due-standup + periodic-report check is one
	// Interval job, so no `for { sleep }` loop lives outside the scheduler.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	sched := scheduler.New()
	co.Register(sched)
	go sched.Run(ctx)

	// The agent tier may not be up yet when this process starts (the unit only
	// orders after the comms daemon), and the owner handle was previously read
	// once and never retried — leaving mainUser empty for the whole lifetime of
	// the process, so a Telegram-forwarded owner was not recognised as admin.
	if e.MainUser() == "" {
		go refreshMainUser(ctx, e)
	}

	serveCommands(ctx, e, co)
}

// resolveMainUser reads the owner handle from the agent tier. Returns "" when the
// agent is unreachable or has no main_user set.
func resolveMainUser() string {
	ac, err := agentclient.New()
	if err != nil {
		return ""
	}
	v, err := ac.Command("settings get main_user", "")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

// refreshMainUser retries the owner lookup until it succeeds or ctx is done.
func refreshMainUser(ctx context.Context, e *Engine) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if u := resolveMainUser(); u != "" {
				e.SetMainUser(u)
				log.Println("[team] owner resolved:", u)
				return
			}
		}
	}
}

// alreadyRunning reports whether another process is serving the socket. Without
// this check the unconditional Remove below silently steals the socket from a
// live instance: the systemd service keeps running but every client reaches the
// stray process instead.
func alreadyRunning(path string) bool {
	c, err := net.DialTimeout("unix", path, 2*time.Second)
	if err != nil {
		return false // nothing listening (or a stale socket file we may replace)
	}
	_ = c.Close()
	return true
}

func serveCommands(ctx context.Context, e *Engine, co *Coordinator) {
	path := teamSocketPath()
	if alreadyRunning(path) {
		log.Fatalf("[team] another instance is already serving %s", path)
	}
	_ = os.Remove(path)
	var l net.Listener
	if err := withOwnerOnlyUmask(func() error {
		var err error
		l, err = net.Listen("unix", path)
		return err
	}); err != nil {
		log.Fatalf("[team] listen %s: %v", path, err)
	}
	_ = os.Chmod(path, 0o600)
	log.Println("[team] listening on", path)

	// Unblock Accept on shutdown. Without this the loop below ignored ctx
	// entirely, so SIGTERM cancelled the scheduler but never returned from
	// Accept: systemd waited out its 90s stop timeout and then SIGKILLed the
	// process, killing in-flight requests and leaving the socket file behind.
	var wg sync.WaitGroup
	go func() {
		<-ctx.Done()
		log.Println("[team] shutting down")
		_ = l.Close()
	}()
	defer func() {
		wg.Wait()
		_ = os.Remove(path)
	}()

	for {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		wg.Add(1)
		go func(c net.Conn) {
			defer wg.Done()
			defer c.Close()
			defer func() {
				if r := recover(); r != nil {
					writeResp(c, cmdResponse{Error: "internal error"})
				}
			}()
			line, err := bufio.NewReader(c).ReadBytes('\n')
			if err != nil && len(line) == 0 {
				return
			}
			var req cmdRequest
			if json.Unmarshal(line, &req) != nil {
				writeResp(c, cmdResponse{Error: "bad request"})
				return
			}
			// A standup interview result posted back by the errands component.
			if req.Result != nil {
				co.OnResult(*req.Result)
				writeResp(c, cmdResponse{OK: true})
				return
			}
			actor := req.Actor
			if actor == "" {
				actor = "@owner"
			}
			reply, cont, err := e.Handle(actor, req.Text)
			if err != nil {
				writeResp(c, cmdResponse{Error: err.Error()})
				return
			}
			writeResp(c, cmdResponse{OK: true, Reply: reply, Continue: cont})
		}(conn)
	}
}

func writeResp(c net.Conn, r cmdResponse) {
	b, _ := json.Marshal(r)
	_, _ = c.Write(append(b, '\n'))
}
