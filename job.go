package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// batchSize is how many commands are sent before their answers are read
// back. The server keeps its newest 200 log lines, and a batch writes two
// lines a command, so a batch always fits.
const batchSize = 32

// progress is where a build or a clear stands, for the page and /status.json.
type progress struct {
	Action  string          `json:"action,omitempty"` // build or clear
	State   string          `json:"state"`            // idle, running, stopping, done, stopped, failed
	Step    int             `json:"step"`
	Total   int             `json:"total"`
	Stage   string          `json:"stage,omitempty"`
	Stages  []stageProgress `json:"stages,omitempty"`
	Error   string          `json:"error,omitempty"`
	Resumes bool            `json:"resumes"` // the next build carries on where this one stopped
	Started *time.Time      `json:"started,omitempty"`
	Ended   *time.Time      `json:"ended,omitempty"`
	Seconds float64         `json:"seconds,omitempty"`
	Left    float64         `json:"secondsLeft,omitempty"`
}

type stageProgress struct {
	Name  string `json:"name"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

// runner sends a plan's commands to the server, one job at a time.
type runner struct {
	api   *adminAPI
	delay time.Duration // between two commands
	poll  time.Duration // between two looks at the log
	retry time.Duration // before asking again for chunks that are not loaded
	wait  time.Duration // the longest a batch's answers, or the chunks, may take
	now   func() time.Time
	nonce string

	mu        sync.Mutex
	p         progress
	seq       int
	cancel    context.CancelFunc
	done      chan struct{}
	firstStep int       // the step this run started at
	began     time.Time // when its commands started
	resumeKey string    // the action and plan a stopped job belongs to
	resumeAt  int       // the first of its commands not yet confirmed
}

func newRunner(api *adminAPI, delay time.Duration) *runner {
	raw := make([]byte, 6)
	rand.Read(raw)
	return &runner{api: api, delay: delay, poll: 150 * time.Millisecond, retry: 2 * time.Second, wait: 10 * time.Minute,
		now: time.Now, nonce: hex.EncodeToString(raw), p: progress{State: "idle"}}
}

// snapshot is the progress now.
func (r *runner) snapshot() progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.p
	p.Stages = append([]stageProgress{}, r.p.Stages...)
	p.Resumes = r.resumeAt > 0
	if p.Started != nil {
		end := r.now()
		if p.Ended != nil {
			end = *p.Ended
		}
		p.Seconds = end.Sub(*p.Started).Seconds()
		if done := p.Step - r.firstStep; p.State == "running" && done > 0 && !r.began.IsZero() {
			p.Left = r.now().Sub(r.began).Seconds() / float64(done) * float64(p.Total-p.Step)
		}
	}
	return p
}

func (r *runner) busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.p.State == "running" || r.p.State == "stopping"
}

// start begins a build or a clear of the plan. A job that was stopped or
// failed part way carries on from its first unconfirmed command, unless
// fresh says to begin again.
func (r *runner) start(action string, pl *plan, fresh bool) error {
	body := pl.build
	if action == "clear" {
		body = pl.clear
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.p.State == "running" || r.p.State == "stopping" {
		return errors.New("a job is running: stop it first")
	}
	key := action + ":" + pl.hash
	from := 0
	if !fresh && r.resumeKey == key && r.resumeAt < len(body) {
		from = r.resumeAt
	}
	r.resumeKey, r.resumeAt = key, from
	started := r.now().UTC()
	r.p = progress{Action: action, State: "running", Total: len(pl.load) + len(body) + len(pl.release), Started: &started}
	for _, s := range body {
		if n := len(r.p.Stages); n == 0 || r.p.Stages[n-1].Name != s.Stage {
			r.p.Stages = append(r.p.Stages, stageProgress{Name: s.Stage})
		}
		r.p.Stages[len(r.p.Stages)-1].Total++
	}
	r.firstStep, r.began = len(pl.load)+from, time.Time{}
	r.bodyDone(0, from)
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel, r.done = cancel, make(chan struct{})
	go r.run(ctx, pl, body, from)
	return nil
}

// bodyDone records that the first n commands of the body are confirmed.
// The caller holds the lock.
func (r *runner) bodyDone(loaded, n int) {
	r.p.Step = loaded + n
	for i := range r.p.Stages {
		s := &r.p.Stages[i]
		s.Done = max(0, min(n, s.Total))
		n -= s.Done
	}
}

// stop asks the running job to end after the command it is on.
func (r *runner) stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.p.State == "running" {
		r.p.State = "stopping"
		r.cancel()
	}
}

func (r *runner) run(ctx context.Context, pl *plan, body []step, from int) {
	defer close(r.done)
	loaded, err := r.work(ctx, pl, body, from)
	if loaded {
		// Let the chunks go again, also after a stop or a failure.
		r.setStage("Releasing the chunks")
		// In lots the server's log holds: the chunks are released in as many
		// commands as they were loaded with.
		release, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		var releaseErr error
		for i := 0; i < len(pl.release) && releaseErr == nil; i += batchSize {
			_, releaseErr = r.ask(release, pl.release[i:min(i+batchSize, len(pl.release))])
		}
		cancel()
		if err == nil && releaseErr != nil {
			err = fmt.Errorf("the town is built, but the chunks were not released: %w", releaseErr)
		}
	}
	ended := r.now().UTC()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.p.Ended = &ended
	switch {
	case err == nil:
		r.p.State, r.p.Step, r.p.Stage = "done", r.p.Total, ""
		r.resumeAt = 0
	case errors.Is(err, context.Canceled):
		r.p.State = "stopped"
	default:
		r.p.State, r.p.Error = "failed", sentence(err.Error())
	}
}

func (r *runner) setStage(name string) {
	r.mu.Lock()
	r.p.Stage = name
	r.mu.Unlock()
}

// work loads the chunks and sends the body from its command number from.
// loaded says whether a forceload was sent, and so must be taken back.
func (r *runner) work(ctx context.Context, pl *plan, body []step, from int) (loaded bool, err error) {
	r.setStage("Checking the server")
	if err := r.api.running(ctx); err != nil {
		return false, err
	}
	r.setStage("Loading the chunks")
	// A few chunks at a time, each lot loaded before the next is asked for:
	// asking for the whole plaza at once stalls a small server's main thread
	// long enough for its watchdog to stop it.
	for i, cmd := range pl.load {
		if err := r.exec(ctx, []string{cmd}); err != nil {
			return true, err
		}
		loaded = true
		probes := pl.probes[i*probesPerLoad : min((i+1)*probesPerLoad, len(pl.probes))]
		deadline := r.now().Add(r.wait)
		for {
			answers, err := r.ask(ctx, probes)
			if err != nil {
				return true, err
			}
			if !slices.ContainsFunc(answers, func(a string) bool { return a != "Test passed" }) {
				break
			}
			if r.now().After(deadline) {
				return true, fmt.Errorf("the chunks of %q did not load within %s", cmd, r.wait)
			}
			if err := sleep(ctx, r.retry); err != nil {
				return true, err
			}
		}
		r.mu.Lock()
		r.p.Stage = fmt.Sprintf("Loading the chunks (%d of %d)", i+1, len(pl.load))
		r.mu.Unlock()
	}
	// Every lot was seen loaded above; the whole plaza's tests in one go
	// would not fit the 200 log lines the server keeps.
	r.mu.Lock()
	r.bodyDone(len(pl.load), from)
	r.mu.Unlock()
	r.mu.Lock()
	r.began = r.now()
	r.mu.Unlock()
	for i := from; i < len(body); {
		end := min(i+batchSize, len(body))
		cmds := make([]string, 0, end-i)
		for _, s := range body[i:end] {
			cmds = append(cmds, s.Cmd)
		}
		r.setStage(body[i].Stage)
		if err := r.exec(ctx, cmds); err != nil {
			return true, err
		}
		i = end
		r.mu.Lock()
		r.resumeAt = i
		r.bodyDone(len(pl.load), i)
		r.mu.Unlock()
	}
	return true, nil
}

// exec sends a batch and reads what the game made of it. A fill that found
// its chunk not loaded yet makes the whole batch go again, which changes
// nothing that is already there.
func (r *runner) exec(ctx context.Context, cmds []string) error {
	deadline := r.now().Add(r.wait)
	for {
		answers, err := r.ask(ctx, cmds)
		if err != nil {
			return err
		}
		unloaded := ""
		for i, a := range answers {
			switch {
			case strings.Contains(a, "is not loaded"):
				unloaded = cmds[i]
			case refusal(a):
				return fmt.Errorf("the game refused the command %q: %s", cmds[i], a)
			}
		}
		if unloaded == "" {
			return nil
		}
		if r.now().After(deadline) {
			return fmt.Errorf("the game keeps answering that the position is not loaded, to %q", unloaded)
		}
		if err := sleep(ctx, r.retry); err != nil {
			return err
		}
	}
}

// refusal says whether a line of the game's is it refusing a command, as
// opposed to having nothing to change.
func refusal(answer string) bool {
	for _, start := range []string{"Unknown", "Incorrect", "Expected", "Too many", "Invalid", "Can't", "Could not parse"} {
		if strings.HasPrefix(answer, start) {
			return true
		}
	}
	return false
}

// answerMark is what Paper 26.3 writes before a command's answer in its log.
const answerMark = "]: System chat: "

// ask sends commands in order, with the pause between them, and returns the
// game's answer to each. minecraft-server answers a command with "sent" and
// the game's own answer comes in its log, so ask sends a marker first, a
// test that is always false and carries a number of its own, and reads the
// answers that follow the marker's line.
func (r *runner) ask(ctx context.Context, cmds []string) ([]string, error) {
	r.mu.Lock()
	r.seq++
	marker := fmt.Sprintf("execute if entity @a[tag=town-builder-%s-%d]", r.nonce, r.seq)
	r.mu.Unlock()
	for _, c := range append([]string{marker}, cmds...) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := r.api.command(ctx, c); err != nil {
			return nil, err
		}
		if err := sleep(ctx, r.delay); err != nil {
			return nil, err
		}
	}
	deadline := r.now().Add(r.wait)
	for {
		phase, log, err := r.api.state(ctx)
		if err != nil {
			return nil, err
		}
		if phase != "running" {
			return nil, &notRunning{phase}
		}
		at := -1
		for i, line := range log {
			if line == "> "+marker {
				at = i
			}
		}
		if at < 0 {
			return nil, errors.New("the server's log moved on before the game's answers could be read")
		}
		var answers []string
		for _, line := range log[at+1:] {
			if _, text, ok := strings.Cut(line, answerMark); ok {
				answers = append(answers, strings.TrimSpace(text))
			}
		}
		if len(answers) > len(cmds) {
			return answers[1 : len(cmds)+1], nil
		}
		if r.now().After(deadline) {
			return nil, fmt.Errorf("the game answered %d of %d commands within %s", max(0, len(answers)-1), len(cmds), r.wait)
		}
		if err := sleep(ctx, r.poll); err != nil {
			return nil, err
		}
	}
}

// sleep waits, or returns early with the context's error.
func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// sentence gives an error's text a capital and a full stop.
func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + strings.TrimRight(s[1:], ".") + "."
}
