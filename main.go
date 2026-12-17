// minecraft-town-builder builds a themed town in a Minecraft world: the
// Darkshift goat, enormous, at the centre of a round plaza, and around it a
// monument for each tool Darkshift builds on. It runs beside a
// minecraft-server on Infrared and sends console commands to that server's
// admin API. Its page shows the plan as pictures, drawn from the blocks it
// will place.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// config is what the environment says.
type config struct {
	adminURL     string
	adminToken   string // never logged or shown
	builderToken string // never logged or shown
	x, z, ground int
	delay        time.Duration
	tools        []tool
	problems     []string // settings that could not be read
}

func readConfig(env func(string) string) config {
	c := config{adminURL: strings.TrimSpace(env("MINECRAFT_ADMIN_URL")), adminToken: strings.TrimSpace(env("ADMIN_TOKEN")),
		builderToken: strings.TrimSpace(env("BUILDER_TOKEN")), ground: 64, delay: 20 * time.Millisecond}
	number := func(key string, to *int) {
		if v := strings.TrimSpace(env(key)); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				c.problems = append(c.problems, fmt.Sprintf("%s is %q, not a whole number: using %d.", key, v, *to))
				return
			}
			*to = n
		}
	}
	number("TOWN_X", &c.x)
	number("TOWN_Z", &c.z)
	number("GROUND_Y", &c.ground)
	if v := strings.TrimSpace(env("COMMAND_DELAY")); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 || d > 10*time.Second {
			c.problems = append(c.problems, fmt.Sprintf("COMMAND_DELAY is %q, not a duration from 0 to 10s such as 20ms: using %s.", v, c.delay))
		} else {
			c.delay = d
		}
	}
	if c.adminURL != "" {
		if u, err := url.Parse(c.adminURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			c.problems = append(c.problems, "MINECRAFT_ADMIN_URL is not an http or https address.")
		}
	}
	var err error
	if c.tools, err = parseTools(env("LOGOS")); err != nil {
		c.problems = append(c.problems, sentence(err.Error())+" Using the default monuments.")
		c.tools = defaultTools
	}
	return c
}

// app is the service: the plan, once the logos are fetched, and the runner.
type app struct {
	cfg    config
	logos  *logos
	runner *runner

	mu    sync.Mutex
	plan  *plan
	ready chan struct{} // closed when the first plan is there
}

func newApp(cfg config) *app {
	return &app{cfg: cfg, logos: newLogos(), runner: newRunner(newAdminAPI(cfg.adminURL, cfg.adminToken), cfg.delay),
		ready: make(chan struct{})}
}

// replan fetches the logos and lays the town out again.
func (a *app) replan(ctx context.Context) {
	names := make([]string, len(a.cfg.tools))
	for i, t := range a.cfg.tools {
		names[i] = t.Name
	}
	p := buildPlan(a.cfg.x, a.cfg.z, a.cfg.ground, goatArt(), names, a.logos.all(ctx, a.cfg.tools))
	a.mu.Lock()
	first := a.plan == nil
	a.plan = p
	a.mu.Unlock()
	if first {
		close(a.ready)
	}
}

// current is the plan, waiting for the first one when it is still being made.
func (a *app) current() *plan {
	<-a.ready
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.plan
}

func main() {
	log.SetFlags(log.LUTC | log.Ldate | log.Ltime)
	cfg := readConfig(os.Getenv)
	for _, p := range cfg.problems {
		log.Print(p)
	}
	a := newApp(cfg)
	go func() {
		a.replan(context.Background())
		p := a.current()
		log.Printf("plan %s: %d monuments, %d blocks, %d commands", p.hash, len(p.monuments), p.blocksPlaced(), len(p.build))
	}()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	srv := &http.Server{Addr: ":" + envOr("PORT", "8080"), Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			log.Fatalf("http: %v", err)
		}
	}()
	<-ctx.Done()
	// Stop a build that is running, which also lets the chunks go.
	a.runner.stop()
	if done := a.runner.finished(); done != nil {
		select {
		case <-done:
		case <-time.After(20 * time.Second):
		}
	}
	shut, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	srv.Shutdown(shut)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		page.Execute(w, a.view())
	})
	mux.HandleFunc("GET /status.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(a.view())
	})
	mux.HandleFunc("GET /plan/map.png", func(w http.ResponseWriter, r *http.Request) {
		writePNG(w, mapPNG(a.current(), 2))
	})
	mux.HandleFunc("GET /plan/monument/{n}", func(w http.ResponseWriter, r *http.Request) {
		p := a.current()
		n, err := strconv.Atoi(strings.TrimSuffix(r.PathValue("n"), ".png"))
		if err != nil || n < 0 || n >= len(p.monuments) {
			http.NotFound(w, r)
			return
		}
		scale := 4
		if n == 0 {
			scale = 3
		}
		writePNG(w, elevationPNG(p.monuments[n], scale))
	})
	mux.HandleFunc("POST /build", a.action(func(r *http.Request) (string, error) {
		p := a.current()
		if len(p.problems) > 0 {
			return "", fmt.Errorf("the plan does not fit: %s", strings.TrimRight(p.problems[0], "."))
		}
		if err := a.startable(); err != nil {
			return "", err
		}
		return "The build has started.", a.runner.start("build", p, r.PostFormValue("fresh") != "")
	}))
	mux.HandleFunc("POST /clear", a.action(func(r *http.Request) (string, error) {
		if err := a.startable(); err != nil {
			return "", err
		}
		return "The clear has started.", a.runner.start("clear", a.current(), r.PostFormValue("fresh") != "")
	}))
	mux.HandleFunc("POST /stop", a.action(func(r *http.Request) (string, error) {
		a.runner.stop()
		return "Stopping after the command it is on.", nil
	}))
	mux.HandleFunc("POST /logos", a.action(func(r *http.Request) (string, error) {
		if a.runner.busy() {
			return "", fmt.Errorf("a job is running: stop it first")
		}
		a.current()
		a.replan(r.Context())
		return "The logos were fetched again.", nil
	}))
	return mux
}

// startable says why a job cannot start, before a command is sent.
func (a *app) startable() error {
	switch {
	case a.cfg.adminURL == "":
		return errNoURL
	case a.cfg.adminToken == "":
		return errNoToken
	}
	return nil
}

func writePNG(w http.ResponseWriter, raw []byte) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "max-age=3600")
	w.Write(raw)
}

// action wraps a change: a POST from this page or a script, with
// BUILDER_TOKEN when that is set. It answers JSON to a script and sends a
// browser back to the page.
func (a *app) action(do func(r *http.Request) (string, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		code, msg := http.StatusOK, ""
		switch {
		case !sameOrigin(r):
			code, msg = http.StatusForbidden, "This request comes from another site."
		case !a.allowed(r):
			code, msg = http.StatusUnauthorized, "That needs the builder token: send it as the form field token or the header X-Builder-Token."
		default:
			done, err := do(r)
			if msg = done; err != nil {
				code, msg = http.StatusConflict, sentence(err.Error())
			}
		}
		if strings.Contains(r.Header.Get("Accept"), "application/json") {
			out := map[string]any{"ok": code < 400}
			if code < 400 {
				out["message"] = msg
			} else {
				out["error"] = msg
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			json.NewEncoder(w).Encode(out)
			return
		}
		if code < 400 {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(code)
		sorryPage.Execute(w, msg)
	}
}

// allowed says whether a POST carries BUILDER_TOKEN, when one is set.
func (a *app) allowed(r *http.Request) bool {
	if a.cfg.builderToken == "" {
		return true
	}
	given := r.Header.Get("X-Builder-Token")
	if given == "" {
		given = r.PostFormValue("token")
	}
	want, got := sha256.Sum256([]byte(a.cfg.builderToken)), sha256.Sum256([]byte(strings.TrimSpace(given)))
	return subtle.ConstantTimeCompare(want[:], got[:]) == 1
}

// sameOrigin is false when the browser says the request comes from another
// site. Browsers say so in Sec-Fetch-Site, which a page cannot set. Without
// it, the Origin header must name the host the request was sent to: the Host
// header, or, behind the platform's edge, which forwards to an internal
// address, the host the edge was reached on (X-Forwarded-Host). Neither
// header can be set by another site's page.
func sameOrigin(r *http.Request) bool {
	switch r.Header.Get("Sec-Fetch-Site") {
	case "same-origin", "none":
		return true
	case "cross-site", "same-site":
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	fwd, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Host"), ",")
	fwd = strings.TrimSpace(fwd)
	return fwd != "" && strings.EqualFold(u.Host, fwd)
}

// finished is closed when the job that is running, if any, has ended.
func (r *runner) finished() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.done
}

// view is what the page and /status.json show. No token is in it.
type view struct {
	Server     string         `json:"minecraftAdminUrl"`
	TokenSet   bool           `json:"adminTokenSet"`
	NeedsToken bool           `json:"builderTokenNeeded"`
	Game       string         `json:"game"`
	Centre     [3]int         `json:"centre"` // x, y of the ground, z
	Radius     int            `json:"radius"`
	Top        int            `json:"top"`
	Plan       string         `json:"plan"` // changes when the town would
	Problems   []string       `json:"problems"`
	Monuments  []monumentView `json:"monuments"`
	Stages     []stage        `json:"stages"`
	Blocks     int            `json:"blocks"`
	Commands   int            `json:"commands"`
	ClearCmds  int            `json:"clearCommands"`
	Estimate   string         `json:"estimate"`
	Stand      string         `json:"stand"`
	Above      string         `json:"above"`
	Job        progress       `json:"job"`
}

type monumentView struct {
	N        int    `json:"n"`
	Name     string `json:"name"`
	Source   string `json:"source"`
	Note     string `json:"note,omitempty"`
	Width    int    `json:"width"`  // of the picture, in blocks
	Height   int    `json:"height"` // of the picture
	Thick    int    `json:"thick"`
	Plinth   [3]int `json:"plinth"` // wide, deep, high
	X        int    `json:"x"`
	Z        int    `json:"z"`
	Top      int    `json:"top"`
	Blocks   int    `json:"blocks"`
	Commands int    `json:"commands"`
}

func (a *app) view() view {
	p := a.current()
	v := view{Server: a.cfg.adminURL, TokenSet: a.cfg.adminToken != "", NeedsToken: a.cfg.builderToken != "",
		Game: "Minecraft Java 26.3 (Paper)", Centre: [3]int{p.cx, p.ground, p.cz}, Radius: plazaRadius, Top: p.top, Plan: p.hash,
		Problems: append(append([]string{}, a.cfg.problems...), p.problems...), Stages: p.stages,
		Blocks: p.blocksPlaced(), Commands: len(p.load) + len(p.build) + len(p.release),
		ClearCmds: len(p.load) + len(p.clear) + len(p.release), Job: a.runner.snapshot()}
	for i, m := range p.monuments {
		v.Monuments = append(v.Monuments, monumentView{N: i, Name: m.Name, Source: m.Source, Note: m.Note, Width: m.img.w, Height: m.img.h,
			Thick: m.thick, Plinth: [3]int{m.plinthW, m.plinthD, m.plinthH}, X: m.cx, Z: m.cz, Top: m.top(),
			Blocks: m.blocks, Commands: m.cmdCount})
	}
	// Each command waits for the delay and for the game: about 15 ms more.
	v.Estimate = (time.Duration(v.Commands) * (a.cfg.delay + 15*time.Millisecond)).Round(time.Minute).String()
	v.Stand = fmt.Sprintf("/tp @s %d %d %d 180 -35", p.cx, p.ground+1, p.cz+95)
	v.Above = fmt.Sprintf("/tp @s %d %d %d 180 20", p.cx, p.ground+150, p.cz+260)
	return v
}

var pageFuncs = template.FuncMap{
	"n": func(n int) string { // 1234567 as 1,234,567
		s := strconv.Itoa(n)
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "," + s[i:]
		}
		return s
	},
	"percent": func(done, total int) int {
		if total == 0 {
			return 0
		}
		return done * 100 / total
	},
	"duration": func(seconds float64) string {
		return (time.Duration(seconds) * time.Second).String()
	},
	"link": func(s string) bool { return strings.HasPrefix(s, "http") },
}

const pageStyle = `<style>
body{font:16px/1.5 system-ui,sans-serif;margin:0;background:#10151c;color:#e8edf2}
main{max-width:60rem;margin:0 auto;padding:2rem 1rem 4rem}
h1{font-size:1.4rem;margin:0 0 1rem}h2{font-size:1.1rem;margin:2.2rem 0 .6rem}
a{color:#8ec5ff}
.phase{display:inline-block;padding:.15rem .6rem;border-radius:1rem;background:#243447;font-weight:600}
.running,.done{background:#1f6f43}.failed{background:#8a2c2c}
.note{background:#1b2430;border-left:3px solid #c9a227;padding:.5rem .8rem;margin:.8rem 0}
table{border-collapse:collapse;width:100%}td,th{text-align:left;padding:.3rem .8rem .3rem 0;vertical-align:top}
th{color:#9fb0c0;font-weight:400}td.num,th.num{text-align:right}
form{display:inline}
input[type=password]{font:inherit;padding:.3rem .5rem;border-radius:.3rem;border:1px solid #3a4a5c;background:#0b0f14;color:inherit}
button{font:inherit;padding:.3rem .8rem;border-radius:.3rem;border:1px solid #3a4a5c;background:#243447;color:inherit;cursor:pointer}
button.danger{border-color:#8a2c2c}
code{background:#0b0f14;padding:.1rem .35rem;border-radius:.3rem;user-select:all}
img{max-width:100%;height:auto;image-rendering:pixelated;border-radius:.3rem}
.bar{background:#0b0f14;border-radius:.3rem;height:.8rem;overflow:hidden}.bar div{background:#1f6f43;height:100%}
.gallery{display:grid;grid-template-columns:repeat(auto-fill,minmax(13rem,1fr));gap:1rem}
.gallery figure{margin:0}.gallery figcaption{font-size:.85rem}
small{color:#9fb0c0}dl{display:grid;grid-template-columns:auto 1fr;gap:.4rem 1.2rem}dt{color:#9fb0c0}dd{margin:0;overflow-wrap:anywhere}
</style>`

var page = template.Must(template.New("page").Funcs(pageFuncs).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
{{if or (eq .Job.State "running") (eq .Job.State "stopping")}}<meta http-equiv="refresh" content="3">{{end}}
<title>Town builder</title>` + pageStyle + `</head><body><main>
<h1>Town builder</h1>
<p>A town for a Minecraft world: the Darkshift goat, {{(index .Monuments 0).Height}} blocks tall, at the centre of a round plaza, and around
it a monument for each tool Darkshift builds on. Every picture on this page is drawn from the blocks that will be placed.</p>

{{range .Problems}}<p class="note">{{.}}</p>{{end}}
{{if not .Server}}<p class="note">Nothing can be built yet. Set <code>MINECRAFT_ADMIN_URL</code> to the Minecraft server's HTTPS address and restart.</p>{{end}}
{{if not .TokenSet}}<p class="note">Nothing can be built yet. Set <code>ADMIN_TOKEN</code>, marked secret, to the Minecraft server's admin token and restart.</p>{{end}}

<h2>Build</h2>
<p><span class="phase {{.Job.State}}">{{.Job.State}}</span>
{{if .Job.Action}}{{.Job.Action}}: step {{n .Job.Step}} of {{n .Job.Total}}{{if .Job.Stage}}, {{.Job.Stage}}{{end}}{{if .Job.Seconds}}, {{duration .Job.Seconds}}{{end}}{{if .Job.Left}}, about {{duration .Job.Left}} left{{end}}{{end}}</p>
{{if .Job.Error}}<p class="note">{{.Job.Error}}</p>{{end}}
{{if .Job.Action}}<div class="bar"><div style="width:{{percent .Job.Step .Job.Total}}%"></div></div>
<table>{{range .Job.Stages}}<tr><td>{{.Name}}</td><td class="num">{{n .Done}} of {{n .Total}}</td></tr>{{end}}</table>{{end}}
<p>
<form method="post" action="/build">{{if .NeedsToken}}<input type="password" name="token" placeholder="Builder token" required> {{end}}<button>{{if .Job.Resumes}}Carry on{{else}}Build{{end}}</button></form>
<form method="post" action="/stop">{{if .NeedsToken}}<input type="password" name="token" placeholder="Builder token" required> {{end}}<button>Stop</button></form>
<form method="post" action="/clear" onsubmit="return confirm('Remove everything on the plaza, up to y={{.Top}}?')">{{if .NeedsToken}}<input type="password" name="token" placeholder="Builder token" required> {{end}}<button class="danger">Clear</button></form>
</p>
<small>Build sends {{n .Commands}} console commands to {{if .Server}}{{.Server}}{{else}}the Minecraft server{{end}} and places {{n .Blocks}} blocks, in about {{.Estimate}}.
It first empties the air over the plaza, so building twice gives the same town. Stop ends it after the command it is on, and Build then carries on from there.
Clear takes the town away again: air over the plaza and a floor of grass, in {{n .ClearCmds}} commands. It does not bring back the land that was there.</small>

<h2>Where to stand</h2>
<p>The plaza's centre is x={{index .Centre 0}}, z={{index .Centre 2}}, its floor at y={{index .Centre 1}}, and it reaches {{.Radius}} blocks out. The goat's front faces south.
For {{.Game}}.</p>
<dl>
<dt>On the plaza, in front of the goat</dt><dd><code>{{.Stand}}</code></dd>
<dt>From the air, the whole town (in creative or spectator mode)</dt><dd><code>{{.Above}}</code></dd>
</dl>

<h2>The plaza from above</h2>
<p><img src="/plan/map.png?v={{.Plan}}" alt="The round plaza from above, north at the top: the goat's plinth at the centre, a road to each of the monuments on the ring, the ring road and the lamps."></p>

<h2>The monuments</h2>
<div class="gallery">{{range .Monuments}}<figure>
<a href="/plan/monument/{{.N}}.png?v={{$.Plan}}"><img src="/plan/monument/{{.N}}.png?v={{$.Plan}}" alt="{{.Name}} in blocks, on its plinth, seen from the front."></a>
<figcaption><strong>{{.Name}}</strong><br>{{.Width}} wide, {{.Height}} tall, {{.Thick}} thick, top at y={{.Top}}<br>
at x={{.X}}, z={{.Z}}<br>{{n .Blocks}} blocks, {{n .Commands}} commands<br>
<small>{{if link .Source}}<a href="{{.Source}}">its project's artwork</a>{{else}}{{.Source}}{{end}}{{if .Note}}<br>{{.Note}}{{end}}</small></figcaption>
</figure>{{end}}</div>
<p><form method="post" action="/logos">{{if .NeedsToken}}<input type="password" name="token" placeholder="Builder token" required> {{end}}<button>Fetch the logos again</button></form></p>
<small>The logos of other projects are theirs. Each is fetched from its project's own artwork when this service starts, and none is kept in its repository.</small>

<h2>What it takes</h2>
<table><tr><th>Part</th><th class="num">Blocks</th><th class="num">Commands</th></tr>
{{range .Stages}}<tr><td>{{.Name}}</td><td class="num">{{if .Blocks}}{{n .Blocks}}{{end}}</td><td class="num">{{n .Commands}}</td></tr>{{end}}
<tr><td>All of it, with loading and releasing the chunks</td><td class="num">{{n .Blocks}}</td><td class="num">{{n .Commands}}</td></tr></table>
<p><small>The same as JSON: <a href="/status.json">/status.json</a>. Plan {{.Plan}}.</small></p>
</main></body></html>
`))

var sorryPage = template.Must(template.New("sorry").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Town builder</title>` + pageStyle + `</head><body><main>
<h1>Town builder</h1>
<p class="note">{{.}}</p>
<p><a href="/">Back to the page</a></p>
</main></body></html>
`))
