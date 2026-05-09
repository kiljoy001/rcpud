//go:build rcpud

package main

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/knusbaum/go9p/client"
)

type ExecState int

const (
	ExecPending ExecState = iota
	ExecRouting
	ExecRunning
	ExecFinished
	ExecFailed
)

func (s ExecState) String() string {
	switch s {
	case ExecPending:
		return "pending"
	case ExecRouting:
		return "routing"
	case ExecRunning:
		return "running"
	case ExecFinished:
		return "finished"
	case ExecFailed:
		return "failed"
	}
	return "unknown"
}

// RemoteExec tracks the lifecycle of an execution request routed to 9front.
type RemoteExec struct {
	ID         string
	Path       string
	Args       []string
	State      ExecState
	ExitCode   int
	CreatedAt  time.Time
	FinishedAt time.Time
	
	// Channels for the state machine
	done chan struct{}
}

// SmartExecManager orchestrates the "Smart Execution" routing.
type SmartExecManager struct {
	mu     sync.Mutex
	client *client.Client // 9P client to 9front terminal
	execs  map[string]*RemoteExec
	lastID int
}

func NewSmartExecManager(cl *client.Client) *SmartExecManager {
	return &SmartExecManager{
		client: cl,
		execs:  make(map[string]*RemoteExec),
	}
}

// WaitForLast blocks until the most recently submitted execution finishes.
func (m *SmartExecManager) WaitForLast() (int, error) {
	m.mu.Lock()
	id := fmt.Sprintf("%d", m.lastID)
	ex, ok := m.execs[id]
	m.mu.Unlock()

	if !ok {
		return -1, fmt.Errorf("no execution found")
	}

	<-ex.done
	return ex.ExitCode, nil
}

// Submit captures a new execution request and starts the lifecycle goroutine.
func (m *SmartExecManager) Submit(path string, args []string) string {
	m.mu.Lock()
	m.lastID++
	id := fmt.Sprintf("%d", m.lastID)
	ex := &RemoteExec{
		ID:        id,
		Path:      path,
		Args:      args,
		State:     ExecPending,
		CreatedAt: time.Now(),
		done:      make(chan struct{}),
	}
	m.execs[id] = ex
	m.mu.Unlock()

	go m.runLifecycle(ex)
	return id
}

func (m *SmartExecManager) runLifecycle(ex *RemoteExec) {
	log.Printf("[smart-exec] Starting lifecycle for %s: %s", ex.ID, ex.Path)
	
	// 1. Transition to Routing
	m.updateState(ex, ExecRouting)

	// 2. Identify the target file on the client
	// In a true 9front context, we should write to the client's /srv/exec/request
	// For now, we'll simulate the "Hand-off"
	err := m.routeToClient(ex)
	if err != nil {
		log.Printf("[smart-exec] Routing failed for %s: %v", ex.ID, err)
		m.updateState(ex, ExecFailed)
		return
	}

	// 3. Transition to Running
	m.updateState(ex, ExecRunning)

	// 4. Wait for completion (Simulated for now)
	// In the real world, this would block on a read from the client or a callback
	select {
	case <-ex.done:
		m.updateState(ex, ExecFinished)
	case <-time.After(10 * time.Second): // Safety timeout
		log.Printf("[smart-exec] %s timed out", ex.ID)
		m.updateState(ex, ExecFailed)
	}
	
	ex.FinishedAt = time.Now()
	log.Printf("[smart-exec] Lifecycle finished for %s with state %s", ex.ID, ex.State)
}

func (m *SmartExecManager) updateState(ex *RemoteExec, s ExecState) {
	m.mu.Lock()
	ex.State = s
	m.mu.Unlock()
}

func (m *SmartExecManager) routeToClient(ex *RemoteExec) error {
	if m.client == nil {
		return fmt.Errorf("no 9front client connected")
	}

	// The "Plan 9 Move": Write the request to the client's exported /srv/exec/request
	// If the client doesn't support this, it will fail here.
	reqPath := "srv/exec/request"
	data := strings.Join(append([]string{ex.Path}, ex.Args...), "\x00")
	
	f, err := m.client.Open(reqPath, 02) // OWRITE
	if err != nil {
		return fmt.Errorf("client does not support remote execution (/srv/exec/request not found): %w", err)
	}
	defer f.Close()

	_, err = f.WriteAt([]byte(data), 0)
	return err
}

func (m *SmartExecManager) Finish(id string, exitCode int) {
	m.mu.Lock()
	ex, ok := m.execs[id]
	if ok {
		ex.ExitCode = exitCode
		close(ex.done)
	}
	m.mu.Unlock()
}
