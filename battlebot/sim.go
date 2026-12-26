package battlebot

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"wwfc/ffcmatch"
	"wwfc/logging"

	"golang.org/x/sys/unix"
)

// Batch 84: the bot's AI is the decomp's battle simulator in serve mode (ffc_replay 1.1, FFC_SERVE=1; protocol in
// the decomp's replay/BOT.md): one long-lived process per bot match, JSON lines in, JSON lines out, every answer ending
// with {"type":"done"}. The process holds no state the server relies on (each request replays the battle log), so a
// process that dies, hangs or answers nonsense only costs that one match: the bot gives up cleanly.
//
// Each process: niceness 19 (its search forks inherit it), its own process group (killed as a whole), killed if the
// server dies (Pdeathsig), an address-space limit (battle_bot_mem_mb), and its own temporary directory (removed after).
// At most battle_bot_max run at once (the same cap as bot seats).

// Line is one decoded JSON answer line.
type Line map[string]any

// Type is the line's "type".
func (l Line) Type() string { s, _ := l["type"].(string); return s }

// Str returns a string field.
func (l Line) Str(k string) string { s, _ := l[k].(string); return s }

// Int returns a number field (-1 if missing).
func (l Line) Int(k string) int {
	if f, ok := l[k].(float64); ok {
		return int(f)
	}
	return -1
}

// Sim is a running AI process.
type Sim interface {
	// Do sends one request and returns its answer lines up to and including "done". Any error (the process ended, no
	// "done" within timeout, a line that is not JSON) is final: the process is killed.
	Do(req map[string]any, timeout time.Duration) ([]Line, error)
	Close()
}

// StartSim starts an AI process (tests replace it).
var StartSim = startSimProcess

var (
	ErrSimFull = errors.New("all AI processes are busy")
	// ErrAIBusy: a request got no turn on the AI; its process is fine.
	ErrAIBusy = errors.New("waited too long for the AI (other bot matches busy)")
	simCount  atomic.Int32
)

// SimsRunning is the number of AI processes alive now.
func SimsRunning() int { return int(simCount.Load()) }

// simStartWait bounds the process start (exec + its "ready" line).
var simStartWait = 10 * time.Second

// simInput is the pipe or the connection to the process.
type simInput interface {
	io.WriteCloser
	SetWriteDeadline(time.Time) error
}

type simProc struct {
	exempt bool      // batch 90: not a match's process (no seat, no aiSlot)
	cmd    *exec.Cmd // nil: it runs in its own service (battle_bot_ai_socket)
	stdin  simInput
	lines  chan []byte
	tmp    string
	mu     sync.Mutex // one request at a time
	closed atomic.Bool
	once   sync.Once
	exited chan struct{}
	quit   chan struct{} // closed by Close: the reader stops handing lines on
}

// simCommand is the command line and environment of an AI process. Tests run a fake serve process instead
// (SetSimCommandForTest); the self-test loop may be reading it at that moment, hence the atomic (batch 93).
var simCommand atomic.Pointer[func(ffcmatch.Config) (path string, args []string, env []string)]

func init() { SetSimCommandForTest(liveSimCommand) }

// SetSimCommandForTest replaces the AI's command line and returns a function that puts the old one back.
func SetSimCommandForTest(f func(ffcmatch.Config) (string, []string, []string)) (restore func()) {
	old := simCommand.Swap(&f)
	return func() { simCommand.Store(old) }
}

func liveSimCommand(c ffcmatch.Config) (path string, args []string, env []string) {
	return c.BattleBotSimPath(), nil, []string{"FFC_SERVE=1", "FFC_ROM=" + c.BattleBotPackPath(), "PATH=/usr/bin:/bin"}
}

func startSimProcess() (Sim, error) { return startSim(false) }

// startSimExempt starts an AI process that is not a match's (batch 90: the self-test): it does not take one of the
// battle_bot_max seats and its requests do not queue for aiSlot, so a self-test never makes a real reservation wait
// or fail.
func startSimExempt() (Sim, error) { return startSim(true) }

func startSim(exempt bool) (Sim, error) {
	c := ffcmatch.GetConfig()
	if !exempt {
		if n := simCount.Add(1); int(n) > c.BattleBotLimit() {
			simCount.Add(-1)
			return nil, ErrSimFull
		}
	}
	ok := false
	defer func() {
		if !ok && !exempt {
			simCount.Add(-1)
		}
	}()
	if c.BattleBotAISocket != "" {
		p, err := dialSim(c.BattleBotAISocket, exempt)
		ok = err == nil
		if err != nil {
			return nil, err
		}
		return p.started()
	}
	path, args, env := (*simCommand.Load())(c)
	tmp, err := os.MkdirTemp("", "ffc-bot-")
	if err != nil {
		return nil, err
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		os.RemoveAll(tmp)
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		os.RemoveAll(tmp)
		return nil, err
	}
	// Builder review of batch 84: start it already at the lowest priority and under the memory limit, through
	// prlimit and nice (each sets its limit on itself and then execs the next, so the simulator never runs without
	// them, and keeps the same pid). Only where those tools are missing do the limits fall back to being set just
	// after start.
	lim := c.BattleBotMemBytes()
	wrapped, cmdPath, cmdArgs := wrapLimits(path, args, lim)
	cmd := exec.Command(cmdPath, cmdArgs...)
	cmd.Env = append(env, "TMPDIR="+tmp)
	cmd.Dir = tmp
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	// Pdeathsig fires when the OS thread that started the child exits, not the process; Go can retire threads, so
	// start it from a locked thread (builder review). Close also kills the whole process group, which is the real
	// guarantee; Pdeathsig only covers the server dying.
	runtime.LockOSThread()
	err = cmd.Start()
	runtime.UnlockOSThread()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		os.RemoveAll(tmp)
		return nil, err
	}
	inR.Close()
	outW.Close()
	pid := cmd.Process.Pid
	if !wrapped {
		// Fallback (no prlimit/nice on this host): lowest priority and the memory limit right after start.
		if err := syscall.Setpriority(syscall.PRIO_PROCESS, pid, 19); err != nil {
			logging.Warn("BATTLEBOT", "AI process: could not lower its priority:", err.Error())
		}
		if lim > 0 {
			if err := unix.Prlimit(pid, unix.RLIMIT_AS, &unix.Rlimit{Cur: lim, Max: lim}, nil); err != nil {
				logging.Warn("BATTLEBOT", "AI process: could not set its memory limit:", err.Error())
			}
		}
	}
	p := &simProc{exempt: exempt, cmd: cmd, stdin: inW, lines: make(chan []byte, 64), tmp: tmp, exited: make(chan struct{}), quit: make(chan struct{})}
	go p.read(outR)
	go func() {
		_ = cmd.Wait()
		close(p.exited)
	}()
	ok = true
	return p.started()
}

// dialSim (batch 159) connects to the AI's own service (systemd: a socket with Accept=yes starts one process per connection, whose
// limits are in the unit; deploy/ffc-bot-ai*). The process ends when the connection does.
func dialSim(path string, exempt bool) (*simProc, error) {
	conn, err := net.DialTimeout("unix", path, simDialWait)
	if err != nil {
		return nil, fmt.Errorf("the AI service: %v", err)
	}
	p := &simProc{exempt: exempt, stdin: conn, lines: make(chan []byte, 64), exited: make(chan struct{}), quit: make(chan struct{})}
	go func() {
		p.read(conn)
		close(p.exited)
	}()
	return p, nil
}

const simDialWait = 3 * time.Second

// started waits for the process's first line.
func (p *simProc) started() (Sim, error) {
	ready, err := p.next(time.Now().Add(simStartWait))
	if err != nil {
		p.Close()
		return nil, fmt.Errorf("AI process did not start: %v", err)
	}
	if ready.Type() != "ready" {
		p.Close()
		return nil, fmt.Errorf("AI process did not say ready: %v", ready)
	}
	return p, nil
}

func (p *simProc) read(r io.ReadCloser) {
	defer close(p.lines)
	defer r.Close()
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 1<<20 {
			return // nothing it sends is that long
		}
		if len(line) > 0 && line[len(line)-1] == '\n' {
			select {
			case p.lines <- line:
			case <-p.quit:
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (p *simProc) next(deadline time.Time) (Line, error) {
	t := time.NewTimer(time.Until(deadline))
	defer t.Stop()
	select {
	case b, ok := <-p.lines:
		if !ok {
			return nil, errors.New("the AI process ended")
		}
		var l Line
		if err := json.Unmarshal(b, &l); err != nil {
			return nil, fmt.Errorf("the AI process sent a line that is not JSON")
		}
		return l, nil
	case <-t.C:
		return nil, errors.New("the AI process did not answer in time")
	}
}

// Batch 85 (memory audit): every team/state/choose request makes the simulator fork a worker that loads the whole
// 54 MB data pack, so requests from several bot matches at once multiply memory, while on one CPU core running them
// in parallel gains nothing. aiSlot lets one such request run at a time across all matches; msg requests (no fork)
// skip it. A request waits at most aiQueueWait for the slot; its own timeout starts once it has the slot.
var (
	aiSlot      = make(chan struct{}, 1)
	aiQueueWait = 12 * time.Second
)

// AIQueueWait is the longest a request waits for its turn before its own time starts.
func AIQueueWait() time.Duration { return aiQueueWait }

func (p *simProc) Do(req map[string]any, timeout time.Duration) ([]Line, error) {
	if op, _ := req["op"].(string); op != "msg" && !p.exempt {
		select {
		case aiSlot <- struct{}{}:
			defer func() { <-aiSlot }()
		case <-p.quit:
			return nil, errors.New("the AI process is closed")
		case <-time.After(aiQueueWait):
			return nil, ErrAIBusy
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed.Load() {
		return nil, errors.New("the AI process is closed")
	}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(timeout)
	_ = p.stdin.SetWriteDeadline(deadline)
	if _, err := p.stdin.Write(append(b, '\n')); err != nil {
		p.Close()
		return nil, fmt.Errorf("writing to the AI process: %v", err)
	}
	var out []Line
	for {
		l, err := p.next(deadline)
		if err != nil {
			p.Close()
			return nil, err
		}
		out = append(out, l)
		if l.Type() == "done" {
			return out, nil
		}
		limit := 1000
		if v, _ := req["verbose"].(bool); v { // every event of the battle so far
			limit = 20000
		}
		if len(out) > limit {
			p.Close()
			return nil, errors.New("the AI process answer has no end")
		}
	}
}

// Close kills the process (its whole group: the search forks too) and frees its slot. Safe to call more than once and
// from any goroutine, also while a Do is waiting (Do then fails).
func (p *simProc) Close() {
	p.once.Do(func() {
		p.closed.Store(true)
		close(p.quit)
		_ = p.stdin.Close() // a live process sees EOF and exits; a hung one is killed below
		if p.cmd == nil {   // its service ends it
			if !p.exempt {
				simCount.Add(-1)
			}
			return
		}
		pid := p.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = p.cmd.Process.Kill()
		go func() {
			select {
			case <-p.exited:
			case <-time.After(10 * time.Second):
				logging.Error("BATTLEBOT", "AI process did not exit after kill")
			}
			_ = syscall.Kill(-pid, syscall.SIGKILL) // forks left behind
			os.RemoveAll(p.tmp)
			if !p.exempt {
				simCount.Add(-1)
			}
		}()
	})
}

// Paths of the limit wrappers (vars for tests).
var (
	prlimitPath = "/usr/bin/prlimit"
	nicePath    = "/usr/bin/nice"
)

// wrapLimits returns the command that runs path with args under nice 19 and, when lim > 0, an address-space limit
// of lim bytes: prlimit --as=lim -- nice -n 19 path args. wrapped is false (and path is returned unchanged) when
// either tool is missing.
func wrapLimits(path string, args []string, lim uint64) (wrapped bool, cmdPath string, cmdArgs []string) {
	if _, err := os.Stat(nicePath); err != nil {
		return false, path, args
	}
	inner := append([]string{"-n", "19", path}, args...)
	if lim == 0 {
		return true, nicePath, inner
	}
	if _, err := os.Stat(prlimitPath); err != nil {
		return false, path, args
	}
	return true, prlimitPath, append([]string{fmt.Sprintf("--as=%d", lim), "--", nicePath}, inner...)
}
