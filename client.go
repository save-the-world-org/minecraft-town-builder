package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// maxCommand is the longest command minecraft-server's console takes.
const maxCommand = 256

// What the Minecraft server's admin API can say no with. Each is a sentence
// for the page.
var (
	errNoToken = errors.New("ADMIN_TOKEN is not set: set it to the Minecraft server's admin token, as a secret")
	errNoURL   = errors.New("MINECRAFT_ADMIN_URL is not set: set it to the Minecraft server's HTTPS address")
	errRefused = errors.New("the Minecraft server refused the token: ADMIN_TOKEN here must equal ADMIN_TOKEN there")
	errLocked  = errors.New("the Minecraft server takes no token for a minute, after too many wrong ones: try again then")
	errNoAdmin = errors.New("the Minecraft server has no admin API at that address: its ADMIN_TOKEN is not set, or MINECRAFT_ADMIN_URL is wrong")
)

// notRunning is the server in a phase that takes no commands.
type notRunning struct{ phase string }

func (e *notRunning) Error() string {
	return fmt.Sprintf("the Minecraft server is not running: its phase is %q. It takes commands only while it is running", e.phase)
}

// adminAPI talks to minecraft-server's admin API. The token goes in the
// Authorization header and nowhere else.
type adminAPI struct {
	base  string
	token string
	http  *http.Client
	// retries is how many times a request that got no answer is sent again,
	// and backoff the first wait, doubled each time.
	retries int
	backoff time.Duration
}

func newAdminAPI(base, token string) *adminAPI {
	return &adminAPI{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{Timeout: 30 * time.Second},
		retries: 5, backoff: 2 * time.Second}
}

// do sends one request, and sends it again, a few times with a longer wait
// each time, when the server did not answer or its edge answered for it
// (502, 503, 504, 52x): a build is thousands of requests over the internet,
// and one slow one must not end it. Sending a command twice is harmless:
// every command sets blocks to what they should be.
func (a *adminAPI) do(ctx context.Context, method, path string, form url.Values) ([]byte, int, error) {
	var (
		raw  []byte
		code int
		err  error
	)
	for try := 0; ; try++ {
		raw, code, err = a.once(ctx, method, path, form)
		edge := code == http.StatusBadGateway || code == http.StatusServiceUnavailable ||
			code == http.StatusGatewayTimeout || (code >= 520 && code <= 524)
		silent := err != nil && code == 0 && ctx.Err() == nil && !errors.Is(err, errNoURL) && !errors.Is(err, errNoToken)
		if try >= a.retries || (!edge && !silent) {
			return raw, code, err
		}
		select {
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		case <-time.After(a.backoff << try):
		}
	}
}

// once sends one request.
func (a *adminAPI) once(ctx context.Context, method, path string, form url.Values) ([]byte, int, error) {
	if a.base == "" {
		return nil, 0, errNoURL
	}
	if a.token == "" {
		return nil, 0, errNoToken
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return nil, 0, fmt.Errorf("MINECRAFT_ADMIN_URL is not an address: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		return nil, 0, fmt.Errorf("the Minecraft server did not answer: %v", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, resp.StatusCode, errRefused
	case http.StatusTooManyRequests:
		return nil, resp.StatusCode, errLocked
	case http.StatusNotFound:
		return nil, resp.StatusCode, errNoAdmin
	}
	return raw, resp.StatusCode, nil
}

// state is the server's phase and the newest lines of its log.
func (a *adminAPI) state(ctx context.Context) (phase string, log []string, err error) {
	raw, code, err := a.do(ctx, http.MethodGet, "/admin/players.json", nil)
	if err != nil {
		return "", nil, err
	}
	var out struct {
		Phase string   `json:"phase"`
		Log   []string `json:"log"`
	}
	if code != http.StatusOK || json.Unmarshal(raw, &out) != nil || out.Phase == "" {
		return "", nil, fmt.Errorf("the Minecraft server answered %d to /admin/players.json, not its state", code)
	}
	return out.Phase, out.Log, nil
}

// command sends one console command. The server answers that it was sent;
// what the game made of it comes in the log.
func (a *adminAPI) command(ctx context.Context, line string) error {
	if len([]rune(line)) > maxCommand {
		return fmt.Errorf("a command of %d characters is longer than the console's %d", len([]rune(line)), maxCommand)
	}
	raw, code, err := a.do(ctx, http.MethodPost, "/admin/command", url.Values{"command": {line}})
	if err != nil {
		return err
	}
	if code == http.StatusOK {
		return nil
	}
	var out struct {
		Error string `json:"error"`
	}
	json.Unmarshal(raw, &out)
	if code == http.StatusConflict {
		phase, _, err := a.state(ctx)
		if err == nil && phase != "running" {
			return &notRunning{phase}
		}
	}
	return fmt.Errorf("the Minecraft server answered %d to a command: %s", code, strings.TrimSpace(out.Error))
}

// running is nil when the server takes commands.
func (a *adminAPI) running(ctx context.Context) error {
	phase, _, err := a.state(ctx)
	if err != nil {
		return err
	}
	if phase != "running" {
		return &notRunning{phase}
	}
	return nil
}
