package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// testPlan is a whole town with signboards for the tools, so no test fetches
// anything.
func testPlan(x, z int) *plan {
	names := make([]string, len(defaultTools))
	arts := make([]art, len(defaultTools))
	for i, tl := range defaultTools {
		ground, _ := concreteID(tl.Color)
		names[i] = tl.Name
		arts[i] = art{grid: board(tl.Name, toolWidth, toolHeight, ground), source: "block letters"}
	}
	return buildPlan(x, z, 64, goatArt(), names, arts)
}

func TestNearestBlock(t *testing.T) {
	for _, c := range []struct {
		rgb  color.NRGBA
		want string
	}{
		{rgb(255, 255, 255), "snow_block"},
		{rgb(0, 0, 0), "black_concrete"},
		{rgb(150, 30, 30), "red_concrete"},
		{rgb(50, 108, 229), "light_blue_concrete"}, // Kubernetes blue
		{rgb(240, 180, 30), "yellow_concrete"},
		{rgb(120, 122, 118), "light_gray_concrete"},
	} {
		if got := blocks[nearestBlock(c.rgb)].name; got != c.want {
			t.Errorf("%v: %s, want %s", c.rgb, got, c.want)
		}
	}
	// Whatever the colour, only a palette block is chosen.
	for r := 0; r < 256; r += 51 {
		for g := 0; g < 256; g += 51 {
			for b := 0; b < 256; b += 51 {
				if id := nearestBlock(rgb(uint8(r), uint8(g), uint8(b))); !blocks[id].palette {
					t.Fatalf("%d,%d,%d became %s, which is not in the palette", r, g, b, blocks[id].name)
				}
			}
		}
	}
}

// A picture with a transparent margin: red on the left, blue on the right,
// and a transparent hole in the red.
func twoColours() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 60, 40))
	for y := 10; y < 30; y++ {
		for x := 10; x < 50; x++ {
			c := rgb(142, 33, 33)
			if x >= 30 {
				c = rgb(45, 47, 143)
			}
			if x >= 14 && x < 18 && y >= 14 && y < 18 {
				c = color.NRGBA{}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func TestImageGrid(t *testing.T) {
	g := imageGrid(twoColours(), 100, 5) // 40 by 20 of picture, to 5 rows
	if g.w != 10 || g.h != 5 {
		t.Fatalf("the grid is %d by %d, want 10 by 5: the margin is cut and the shape kept", g.w, g.h)
	}
	red, blue := blockID("red_concrete"), blockID("blue_concrete")
	for y := range g.h {
		for x := range g.w {
			want := red
			if x >= 5 {
				want = blue
			}
			if x == 1 && y == 1 {
				want = nothing // the hole
			}
			if g.at(x, y) != want {
				t.Errorf("cell %d,%d is %s, want %s", x, y, blocks[g.at(x, y)].name, blocks[want].name)
			}
		}
	}
	if g.count() != 49 {
		t.Errorf("%d blocks, want 49", g.count())
	}
	// Too wide for the width it may take: the width decides.
	if g := imageGrid(twoColours(), 6, 5); g.w != 6 || g.h != 3 {
		t.Errorf("the grid is %d by %d, want 6 by 3", g.w, g.h)
	}
	if g := imageGrid(image.NewNRGBA(image.Rect(0, 0, 8, 8)), 10, 10); g.count() != 0 {
		t.Errorf("a transparent image gave %d blocks", g.count())
	}
	// A pixel less than half opaque is nothing, and one more than half keeps its own colour.
	faint := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	faint.SetNRGBA(0, 0, color.NRGBA{142, 33, 33, 200})
	faint.SetNRGBA(1, 0, color.NRGBA{142, 33, 33, 100})
	if g := imageGrid(faint, 2, 1); g.w != 1 || g.at(0, 0) != red {
		t.Errorf("a half-transparent pixel: %d wide, %s", g.w, blocks[g.at(0, 0)].name)
	}
}

func TestRuns(t *testing.T) {
	got := runs([]cell{0, 1, 1, 1, 0, 2, 2, 1, 0, 0, 3})
	want := []run{{1, 3, 1}, {5, 6, 2}, {7, 7, 1}, {10, 10, 3}}
	if !slices.Equal(got, want) {
		t.Errorf("runs: %v, want %v", got, want)
	}
	if got := runs([]cell{0, 0}); len(got) != 0 {
		t.Errorf("an empty row gave %v", got)
	}
}

// Every block of a grid is in exactly one rectangle, and nothing else is.
func TestRectsCoverEachCellOnce(t *testing.T) {
	for name, g := range map[string]grid{"goat": goatArt().grid, "floor": testPlan(0, 0).floor, "letters": textGrid("ARGO CD", 2, bGlow)} {
		seen := newGrid(g.w, g.h)
		rs := rects(g)
		for _, r := range rs {
			for y := r.y0; y <= r.y1; y++ {
				for x := r.x0; x <= r.x1; x++ {
					if seen.at(x, y) != nothing {
						t.Fatalf("%s: cell %d,%d is in two rectangles", name, x, y)
					}
					seen.set(x, y, r.c)
				}
			}
		}
		if !slices.Equal(seen.cells, g.cells) {
			t.Errorf("%s: the rectangles do not give the grid back", name)
		}
		rowRuns := 0
		for y := range g.h {
			rowRuns += len(runs(g.cells[y*g.w : (y+1)*g.w]))
		}
		if len(rs) > rowRuns {
			t.Errorf("%s: %d rectangles, more than its %d runs", name, len(rs), rowRuns)
		}
	}
}

func TestSplitBox(t *testing.T) {
	for _, b := range []box{{0, 0, 0, 31, 31, 31}, {0, 0, 0, 32, 31, 31}, {-170, 65, -3, 170, 290, 3}, {5, 5, 5, 5, 5, 5}, {0, 0, 0, 40000, 0, 0}, {0, 65, 0, 185, 254, 4}} {
		parts := splitBox(b, fillLimit)
		total := 0
		for _, p := range parts {
			if p.volume() > fillLimit || p.volume() < 1 {
				t.Errorf("%v: a piece of %d blocks", b, p.volume())
			}
			if p.x0 < b.x0 || p.x1 > b.x1 || p.y0 < b.y0 || p.y1 > b.y1 || p.z0 < b.z0 || p.z1 > b.z1 {
				t.Errorf("%v: the piece %v is outside it", b, p)
			}
			total += p.volume()
		}
		if total != b.volume() {
			t.Errorf("%v: the pieces hold %d blocks, want %d", b, total, b.volume())
		}
		if least := (b.volume() + fillLimit - 1) / fillLimit; len(parts) > 2*least {
			t.Errorf("%v: %d pieces where %d would do", b, len(parts), least)
		}
	}
	if n := len(splitBox(box{0, 0, 0, 31, 31, 31}, fillLimit)); n != 1 {
		t.Errorf("a box of exactly the limit is %d fills", n)
	}
}

// parseFill reads a fill or setblock command back.
func parseFill(t *testing.T, cmd string) (b box, name string) {
	t.Helper()
	if _, err := fmt.Sscanf(cmd, "fill %d %d %d %d %d %d minecraft:%s", &b.x0, &b.y0, &b.z0, &b.x1, &b.y1, &b.z1, &name); err == nil {
		return b, name
	}
	if _, err := fmt.Sscanf(cmd, "setblock %d %d %d minecraft:%s", &b.x0, &b.y0, &b.z0, &name); err != nil {
		t.Fatalf("not a fill or a setblock: %q", cmd)
	}
	b.x1, b.y1, b.z1 = b.x0, b.y0, b.z0
	return b, name
}

func TestCommandsStayInsideTheTownAndTheLimits(t *testing.T) {
	p := testPlan(1000, -2000)
	known := map[string]bool{}
	for _, b := range blocks {
		known[b.name] = true
	}
	for _, body := range [][]step{p.build, p.clear} {
		for _, s := range body {
			b, name := parseFill(t, s.Cmd)
			switch {
			case len(s.Cmd) > maxCommand:
				t.Fatalf("%q is longer than the console takes", s.Cmd)
			case !known[name]:
				t.Fatalf("%q places a block the table does not hold", s.Cmd)
			case b.x0 > b.x1 || b.y0 > b.y1 || b.z0 > b.z1:
				t.Fatalf("%q has its corners the wrong way round", s.Cmd)
			case b.volume() > fillLimit:
				t.Fatalf("%q fills %d blocks, over the limit of %d", s.Cmd, b.volume(), fillLimit)
			case b.y0 < p.ground || b.y1 > heightLimit:
				t.Fatalf("%q is below the floor or above y=%d", s.Cmd, heightLimit)
			}
			for _, c := range [][2]int{{b.x0, b.z0}, {b.x0, b.z1}, {b.x1, b.z0}, {b.x1, b.z1}} {
				if math.Hypot(float64(c[0]-p.cx), float64(c[1]-p.cz)) > plazaRadius {
					t.Fatalf("%q (%s) reaches off the plaza", s.Cmd, s.Stage)
				}
			}
		}
	}
	// The chunks are loaded in pieces of at most 256, and each is released.
	if len(p.load) != len(p.release) || len(p.load) == 0 {
		t.Fatalf("%d forceload adds and %d removes", len(p.load), len(p.release))
	}
	for i, c := range p.load {
		var x0, z0, x1, z1 int
		if _, err := fmt.Sscanf(c, "forceload add %d %d %d %d", &x0, &z0, &x1, &z1); err != nil {
			t.Fatalf("%q: %v", c, err)
		}
		if chunks := ((x1-x0)/16 + 1) * ((z1-z0)/16 + 1); chunks > 256 || x0%16 != 0 || (x1+1)%16 != 0 {
			t.Errorf("%q marks %d chunks", c, chunks)
		}
		if want := strings.Replace(c, "add", "remove", 1); p.release[i] != want {
			t.Errorf("release %q, want %q", p.release[i], want)
		}
	}
}

func TestLayout(t *testing.T) {
	p := testPlan(0, 0)
	if len(p.problems) != 0 {
		t.Fatalf("the default town has problems: %v", p.problems)
	}
	if len(p.monuments) != 1+len(defaultTools) {
		t.Fatalf("%d monuments", len(p.monuments))
	}
	goat := p.monuments[0]
	if goat.img.h != goatHeight || goat.cx != 0 || goat.cz != 0 || goat.thick < 3 {
		t.Errorf("the goat is %d tall and %d thick at %d,%d", goat.img.h, goat.thick, goat.cx, goat.cz)
	}
	if p.top > heightLimit || p.clearTop > 319 || p.top != goat.top() {
		t.Errorf("the top is y=%d and the air is cleared to y=%d", p.top, p.clearTop)
	}
	for i, m := range p.monuments {
		f := m.footprint()
		for _, c := range [][2]int{{f.x0, f.z0}, {f.x0, f.z1}, {f.x1, f.z0}, {f.x1, f.z1}} {
			if math.Hypot(float64(c[0]), float64(c[1])) > plazaRadius-2 {
				t.Errorf("%s leaves the plaza at %v", m.Name, c)
			}
		}
		for _, o := range p.monuments[:i] {
			if of := o.footprint(); f.x0 <= of.x1 && of.x0 <= f.x1 && f.z0 <= of.z1 && of.z0 <= f.z1 {
				t.Errorf("%s and %s overlap", o.Name, m.Name)
			}
		}
		if i == 0 {
			continue
		}
		if d := math.Hypot(float64(m.cx), float64(m.cz)); math.Abs(d-ringRadius) > 1 {
			t.Errorf("%s stands %.0f blocks out, want %d", m.Name, d, ringRadius)
		}
		// Its back points away from the centre.
		if m.bx*m.cx+m.bz*m.cz <= 0 {
			t.Errorf("%s does not face the centre", m.Name)
		}
		if m.img.h > toolHeight || m.img.w > toolWidth || m.label.count() == 0 {
			t.Errorf("%s is %d by %d with %d letter blocks", m.Name, m.img.w, m.img.h, m.label.count())
		}
	}
	for _, l := range p.lamps {
		if p.floor.at(l[0]+plazaRadius, l[1]+plazaRadius) == nothing {
			t.Errorf("a lamp at %v is off the plaza", l)
		}
	}
	if len(p.lamps) < 50 {
		t.Errorf("%d lamps", len(p.lamps))
	}

	// A town that cannot be: too high, and said so.
	high := buildPlan(0, 0, 200, goatArt(), nil, nil)
	if len(high.problems) == 0 || !strings.Contains(high.problems[0], "above the limit") {
		t.Errorf("a goat from y=200 has the problems %v", high.problems)
	}
}

// The name reads from left to right on the front and on the back.
func TestLabelReadsOnBothFaces(t *testing.T) {
	a := art{grid: board("L", 20, 20, bWhite)}
	m := newMonument("L", a, 1, 9, 3)
	m.place(100, 0, 64, 1, 0) // east of the centre, its back to the east
	lit := map[[3]int]bool{}
	for _, c := range m.commands() {
		b, name := parseFill(t, c)
		if name != "sea_lantern" {
			continue
		}
		for x := b.x0; x <= b.x1; x++ {
			for y := b.y0; y <= b.y1; y++ {
				for z := b.z0; z <= b.z1; z++ {
					lit[[3]int{x, y, z}] = true
				}
			}
		}
	}
	// An L's foot points right. From the centre, looking east, right is
	// south (+z); from behind, looking west, right is north (-z).
	front, back := m.cx-4, m.cx+4
	y, z0 := m.labelBase(), m.cz+m.labelLeft()
	if !lit[[3]int{front, y, z0 + 4}] || lit[[3]int{front, y + 3, z0 + 4}] || !lit[[3]int{front, y + 6, z0}] {
		t.Error("the L on the front does not read from the centre")
	}
	if !lit[[3]int{back, y, z0}] || lit[[3]int{back, y + 3, z0}] || !lit[[3]int{back, y + 6, z0 + 4}] {
		t.Error("the L on the back does not read from behind")
	}
}

func TestSamePlanTwice(t *testing.T) {
	a, b := testPlan(-40, 77), testPlan(-40, 77)
	if !slices.Equal(a.build, b.build) || !slices.Equal(a.clear, b.clear) || a.hash != b.hash {
		t.Error("two plans of the same town differ")
	}
	if c := testPlan(-40, 78); c.hash == a.hash {
		t.Error("a town one block over has the same plan")
	}
}

func TestBoard(t *testing.T) {
	ground, _ := concreteID("purple")
	g := board("Substrate", toolWidth, toolHeight, ground)
	if g.w > toolWidth || g.h > toolHeight || g.w < toolWidth/2 {
		t.Errorf("the board is %d by %d", g.w, g.h)
	}
	white := 0
	for _, c := range g.cells {
		switch c {
		case bWhite:
			white++
		case ground:
		default:
			t.Fatalf("the board holds %s", blocks[c].name)
		}
	}
	if white == 0 {
		t.Error("the board has no letters")
	}
	if w := textGrid("AB", 2, bGlow).w; w != 22 {
		t.Errorf("two letters at scale 2 are %d wide, want 22", w)
	}
}

func pngBytes(img image.Image) []byte {
	var out bytes.Buffer
	png.Encode(&out, img)
	return out.Bytes()
}

func TestLogoFetchAndFallback(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		switch r.URL.Path {
		case "/logo.png":
			w.Write(pngBytes(twoColours()))
		case "/page.html":
			w.Write([]byte("<html>not a picture</html>"))
		default:
			http.Error(w, "gone", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	l := newLogos()
	ctx := context.Background()

	got := l.art(ctx, tool{Name: "Kubernetes", URL: srv.URL + "/logo.png", Color: "blue"})
	if got.source != srv.URL+"/logo.png" || got.note != "" || got.grid.w != toolWidth || got.grid.h != toolWidth/2 {
		t.Errorf("a fetched logo: source %q, note %q, %d by %d", got.source, got.note, got.grid.w, got.grid.h)
	}
	l.art(ctx, tool{Name: "Kubernetes", URL: srv.URL + "/logo.png"})
	if hits != 1 {
		t.Errorf("the logo was fetched %d times, want once: it is kept in memory", hits)
	}

	for _, path := range []string{"/missing.png", "/page.html"} {
		got := l.art(ctx, tool{Name: "Envoy", URL: srv.URL + path, Color: "orange"})
		if got.source != "block letters" || !strings.Contains(got.note, "could not be fetched") || got.grid.count() == 0 {
			t.Errorf("%s: source %q, note %q, %d blocks", path, got.source, got.note, got.grid.count())
		}
		if orange, _ := concreteID("orange"); got.grid.at(0, 0) != orange {
			t.Errorf("%s: the board is %s", path, blocks[got.grid.at(0, 0)].name)
		}
	}
	srv.Close() // nothing listens any more
	if got := l.art(ctx, tool{Name: "Gitea", URL: srv.URL + "/other.png"}); got.source != "block letters" || got.note == "" {
		t.Errorf("a server that is gone: source %q, note %q", got.source, got.note)
	}
	if got := l.art(ctx, tool{Name: "Substrate"}); got.source != "block letters" || got.note != "" {
		t.Errorf("no address: source %q, note %q", got.source, got.note)
	}
	// The whole plan still stands on letters alone.
	arts := l.all(ctx, []tool{{Name: "One", URL: srv.URL + "/x.png"}, {Name: "Two"}})
	if p := buildPlan(0, 0, 64, goatArt(), []string{"One", "Two"}, arts); len(p.problems) != 0 || len(p.monuments) != 3 {
		t.Errorf("a plan of letters: %v", p.problems)
	}
}

func TestParseTools(t *testing.T) {
	if got, err := parseTools(""); err != nil || len(got) != len(defaultTools) {
		t.Errorf("no LOGOS: %d tools, %v", len(got), err)
	}
	got, err := parseTools(`[{"name":"Helm","url":"https://example.com/helm.png","color":"blue"},{"name":"Envoy"}]`)
	if err != nil || len(got) != 2 || got[0].Name != "Helm" || got[1].URL != "" {
		t.Errorf("two tools: %v, %v", got, err)
	}
	for _, bad := range []string{`{}`, `[]`, `[{"name":""}]`, `[{"name":"A name far too long"}]`, `[{"name":"A","url":"file:///etc/passwd"}]`, `[{"name":"A","color":"mauve"}]`} {
		if _, err := parseTools(bad); err == nil {
			t.Errorf("%s was taken", bad)
		}
	}
}

// fakeServer stands in for minecraft-server's admin API: it takes commands
// with the bearer token and answers each in its log the way Paper does.
type fakeServer struct {
	*httptest.Server
	mu       sync.Mutex
	phase    string
	log      []string
	commands []string
	auth     []string
	answer   func(n int, cmd string) string // nil: the usual answers
}

func newFakeServer(t *testing.T, token string) *fakeServer {
	f := &fakeServer{phase: "running"}
	mux := http.NewServeMux()
	guard := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			f.auth = append(f.auth, r.Header.Get("Authorization"))
			f.mu.Unlock()
			if r.Header.Get("Authorization") != "Bearer "+token {
				w.WriteHeader(http.StatusUnauthorized)
				json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "That token is not right."})
				return
			}
			next(w, r)
		}
	}
	mux.HandleFunc("GET /admin/players.json", guard(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		tail := f.log[max(0, len(f.log)-200):]
		json.NewEncoder(w).Encode(map[string]any{"phase": f.phase, "log": tail})
	}))
	mux.HandleFunc("POST /admin/command", guard(func(w http.ResponseWriter, r *http.Request) {
		cmd := r.PostFormValue("command")
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.phase != "running" {
			w.WriteHeader(http.StatusConflict)
			json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": "The server is " + f.phase + "."})
			return
		}
		if len([]rune(cmd)) > maxCommand {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.commands = append(f.commands, cmd)
		text := ""
		if f.answer != nil {
			text = f.answer(len(f.commands), cmd)
		}
		if text == "" {
			switch {
			case strings.HasPrefix(cmd, "execute if loaded"):
				text = "Test passed"
			case strings.HasPrefix(cmd, "execute if entity"):
				text = "Test failed"
			case strings.HasPrefix(cmd, "forceload add"):
				text = "Marked 256 chunks in minecraft:overworld from [0, 0] to [15, 15] to be force loaded"
			case strings.HasPrefix(cmd, "forceload remove"):
				text = "Unmarked 256 chunks in minecraft:overworld from [0, 0] to [15, 15] for force loading"
			case strings.HasPrefix(cmd, "setblock"):
				text = "Changed the block at 0, 0, 0"
			default:
				text = "Successfully filled 1 block(s)"
			}
		}
		f.log = append(f.log, "> "+cmd, "[12:00:00 INFO]: System chat: "+text)
		json.NewEncoder(w).Encode(map[string]any{"ok": true, "message": "Sent."})
	}))
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

// sent is the commands the game got, the markers and the loaded tests left out.
func (f *fakeServer) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, c := range f.commands {
		if !strings.HasPrefix(c, "execute if") {
			out = append(out, c)
		}
	}
	return out
}

func testRunner(f *fakeServer, token string) *runner {
	r := newRunner(newAdminAPI(f.URL, token), 0)
	r.poll, r.retry, r.wait = time.Millisecond, time.Millisecond, 20*time.Second
	return r
}

func waitDone(t *testing.T, r *runner) progress {
	t.Helper()
	select {
	case <-r.finished():
	case <-time.After(60 * time.Second):
		t.Fatal("the job did not end")
	}
	return r.snapshot()
}

func TestClient(t *testing.T) {
	const token = "the-right-token-0123456789"
	f := newFakeServer(t, token)
	ctx := context.Background()

	api := newAdminAPI(f.URL+"/", token)
	if err := api.running(ctx); err != nil {
		t.Fatalf("running: %v", err)
	}
	if err := api.command(ctx, "fill 0 64 0 1 64 1 minecraft:stone_bricks"); err != nil {
		t.Fatalf("command: %v", err)
	}
	if got := f.sent(); len(got) != 1 || got[0] != "fill 0 64 0 1 64 1 minecraft:stone_bricks" {
		t.Errorf("the server got %q", got)
	}
	for _, a := range f.auth {
		if a != "Bearer "+token {
			t.Errorf("the Authorization header was %q", a)
		}
	}
	if err := api.command(ctx, strings.Repeat("x", maxCommand+1)); err == nil || len(f.sent()) != 1 {
		t.Errorf("a command too long for the console was sent: %v", err)
	}

	// A wrong token is refused, and said so, without the token in the words.
	wrong := newAdminAPI(f.URL, "a-wrong-token-0123456789")
	err := wrong.running(ctx)
	if !errors.Is(err, errRefused) || strings.Contains(err.Error(), "a-wrong-token") {
		t.Errorf("a wrong token: %v", err)
	}
	if err := wrong.command(ctx, "list"); !errors.Is(err, errRefused) {
		t.Errorf("a command with a wrong token: %v", err)
	}

	// A server that is not running takes no command.
	f.mu.Lock()
	f.phase = "starting"
	f.mu.Unlock()
	var phase *notRunning
	if err := api.running(ctx); !errors.As(err, &phase) || phase.phase != "starting" {
		t.Errorf("a starting server: %v", err)
	}
	if err := api.command(ctx, "list"); !errors.As(err, &phase) {
		t.Errorf("a command to a starting server: %v", err)
	}

	// No admin API there, no token here, no address here.
	gone := httptest.NewServer(http.NotFoundHandler())
	defer gone.Close()
	if err := newAdminAPI(gone.URL, token).running(ctx); !errors.Is(err, errNoAdmin) {
		t.Errorf("a server without /admin: %v", err)
	}
	if err := newAdminAPI(f.URL, "").running(ctx); !errors.Is(err, errNoToken) {
		t.Errorf("no token: %v", err)
	}
	if err := newAdminAPI("", token).running(ctx); !errors.Is(err, errNoURL) {
		t.Errorf("no address: %v", err)
	}
}

func TestBuildTwiceSendsTheSameCommands(t *testing.T) {
	const token = "the-right-token-0123456789"
	p := testPlan(0, 0)
	var want []string
	want = append(want, p.load...)
	for _, s := range p.build {
		want = append(want, s.Cmd)
	}
	want = append(want, p.release...)

	var streams [2][]string
	for i := range streams {
		f := newFakeServer(t, token)
		r := testRunner(f, token)
		if err := r.start("build", p, false); err != nil {
			t.Fatal(err)
		}
		if err := r.start("build", p, false); err == nil {
			t.Error("a second build started while the first ran")
		}
		got := waitDone(t, r)
		if got.State != "done" || got.Step != got.Total || got.Total != len(want) || got.Error != "" {
			t.Fatalf("the build ended %s at step %d of %d: %s", got.State, got.Step, got.Total, got.Error)
		}
		for _, s := range got.Stages {
			if s.Done != s.Total {
				t.Errorf("%s: %d of %d", s.Name, s.Done, s.Total)
			}
		}
		streams[i] = f.sent()
	}
	if !slices.Equal(streams[0], want) {
		t.Errorf("the server got %d commands, want the plan's %d in order", len(streams[0]), len(want))
	}
	if !slices.Equal(streams[0], streams[1]) {
		t.Error("two builds sent different commands")
	}
}

func TestStopThenCarryOn(t *testing.T) {
	const token = "the-right-token-0123456789"
	p := testPlan(0, 0)
	f := newFakeServer(t, token)
	r := testRunner(f, token)
	f.answer = func(n int, cmd string) string {
		// Past the loading of the chunks, which is a few at a time now.
		if n == 1500 {
			go r.stop()
		}
		return ""
	}
	if err := r.start("build", p, false); err != nil {
		t.Fatal(err)
	}
	stopped := waitDone(t, r)
	if stopped.State != "stopped" || !stopped.Resumes || stopped.Step >= stopped.Total {
		t.Fatalf("after stop: %s at %d of %d, resumes %v", stopped.State, stopped.Step, stopped.Total, stopped.Resumes)
	}
	first := f.sent()
	if last := first[len(first)-1]; !strings.HasPrefix(last, "forceload remove") {
		t.Errorf("a stopped build ended with %q, not with releasing the chunks", last)
	}
	f.answer = nil
	if err := r.start("build", p, false); err != nil {
		t.Fatal(err)
	}
	if got := waitDone(t, r); got.State != "done" || got.Resumes {
		t.Fatalf("carrying on ended %s: %s", got.State, got.Error)
	}
	// Every command of the build was sent, in order, some of them twice
	// where the stop fell inside a batch.
	all := f.sent()
	i := 0
	var fills []string
	for _, c := range all {
		if !strings.HasPrefix(c, "forceload") {
			fills = append(fills, c)
		}
	}
	for _, c := range fills {
		if i < len(p.build) && c == p.build[i].Cmd {
			i++
		}
	}
	if i != len(p.build) {
		t.Errorf("after carrying on, %d of the build's %d commands were sent in order", i, len(p.build))
	}
	if len(fills) >= 2*len(p.build)-400 {
		t.Errorf("carrying on began again: %d commands for a build of %d", len(fills), len(p.build))
	}
}

func TestRunnerFailures(t *testing.T) {
	const token = "the-right-token-0123456789"
	p := testPlan(0, 0)

	t.Run("refused token", func(t *testing.T) {
		f := newFakeServer(t, token)
		r := testRunner(f, "a-wrong-token-0123456789")
		r.start("build", p, false)
		got := waitDone(t, r)
		if got.State != "failed" || !strings.Contains(got.Error, "refused the token") || strings.Contains(got.Error, "a-wrong-token") {
			t.Errorf("%s: %s", got.State, got.Error)
		}
		if len(f.auth) != 1 {
			t.Errorf("%d requests with a wrong token, want one: five lock the server's admin API", len(f.auth))
		}
	})
	t.Run("not running", func(t *testing.T) {
		f := newFakeServer(t, token)
		f.phase = "fetching"
		r := testRunner(f, token)
		r.start("build", p, false)
		got := waitDone(t, r)
		if got.State != "failed" || !strings.Contains(got.Error, `not running: its phase is "fetching"`) || len(f.sent()) != 0 {
			t.Errorf("%s: %s, %d commands sent", got.State, got.Error, len(f.sent()))
		}
	})
	t.Run("the game refuses a command", func(t *testing.T) {
		f := newFakeServer(t, token)
		f.answer = func(n int, cmd string) string {
			if strings.Contains(cmd, "minecraft:sea_lantern") {
				return "Unknown block type 'minecraft:sea_lantern'"
			}
			return ""
		}
		r := testRunner(f, token)
		r.start("build", p, false)
		got := waitDone(t, r)
		if got.State != "failed" || !strings.Contains(got.Error, "Unknown block type") || !strings.Contains(got.Error, "sea_lantern") {
			t.Errorf("%s: %s", got.State, got.Error)
		}
		sent := f.sent()
		if last := sent[len(sent)-1]; !strings.HasPrefix(last, "forceload remove") {
			t.Errorf("a failed build ended with %q, not with releasing the chunks", last)
		}
	})
	t.Run("chunks that load late", func(t *testing.T) {
		f := newFakeServer(t, token)
		late := map[string]int{}
		f.answer = func(n int, cmd string) string {
			if late[cmd]++; late[cmd] == 1 && (strings.HasPrefix(cmd, "execute if loaded") || cmd == p.clear[40].Cmd) {
				if strings.HasPrefix(cmd, "fill") {
					return "That position is not loaded"
				}
				return "Test failed"
			}
			return ""
		}
		r := testRunner(f, token)
		r.start("clear", p, false)
		got := waitDone(t, r)
		if got.State != "done" || got.Action != "clear" {
			t.Fatalf("%s: %s", got.State, got.Error)
		}
		if late[p.clear[40].Cmd] != 2 {
			t.Errorf("the fill that found its chunk not loaded was sent %d times, want twice", late[p.clear[40].Cmd])
		}
	})
}

func TestPageAndActions(t *testing.T) {
	// No token and no address: the page still shows the plan and says what to set.
	a := newApp(readConfig(func(key string) string {
		return map[string]string{"LOGOS": `[{"name":"Substrate","color":"purple"}]`, "TOWN_X": "ten", "BUILDER_TOKEN": "open-sesame-please"}[key]
	}))
	a.replan(context.Background())
	srv := httptest.NewServer(a.routes())
	defer srv.Close()
	get := func(path string) (int, string, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body bytes.Buffer
		body.ReadFrom(resp.Body)
		return resp.StatusCode, resp.Header.Get("Content-Type"), body.String()
	}
	code, _, html := get("/")
	for _, want := range []string{"Set <code>ADMIN_TOKEN</code>", "Set <code>MINECRAFT_ADMIN_URL</code>", "/tp @s 0 65 95 180 -35", "Substrate", "/plan/map.png", "TOWN_X is &#34;ten&#34;"} {
		if code != 200 || !strings.Contains(html, want) {
			t.Errorf("the page (%d) does not say %q", code, want)
		}
	}
	if strings.Contains(html, "open-sesame") {
		t.Error("the page shows the builder token")
	}
	_, _, status := get("/status.json")
	var v view
	if err := json.Unmarshal([]byte(status), &v); err != nil || v.TokenSet || !v.NeedsToken || len(v.Monuments) != 2 || v.Commands == 0 || v.Job.State != "idle" {
		t.Errorf("status.json: %v %+v", err, v)
	}
	if strings.Contains(status, "open-sesame") {
		t.Error("status.json holds the builder token")
	}
	for _, path := range []string{"/plan/map.png", "/plan/monument/0.png", "/plan/monument/1.png"} {
		code, kind, body := get(path)
		img, err := png.Decode(strings.NewReader(body))
		if code != 200 || kind != "image/png" || err != nil || img.Bounds().Dx() < 200 {
			t.Errorf("%s: %d %s %v", path, code, kind, err)
		}
	}
	if code, _, _ := get("/plan/monument/2.png"); code != 404 {
		t.Errorf("a monument that is not there: %d", code)
	}

	post := func(path, token, origin string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(url.Values{"token": {token}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body bytes.Buffer
		body.ReadFrom(resp.Body)
		return resp.StatusCode, body.String()
	}
	for _, path := range []string{"/build", "/clear", "/stop", "/logos"} {
		if code, _ := post(path, "", ""); code != http.StatusUnauthorized {
			t.Errorf("POST %s without the builder token: %d", path, code)
		}
		if code, _ := post(path, "not-it", ""); code != http.StatusUnauthorized {
			t.Errorf("POST %s with a wrong builder token: %d", path, code)
		}
	}
	if code, _ := post("/stop", "open-sesame-please", "https://elsewhere.example"); code != http.StatusForbidden {
		t.Errorf("a POST from another site: %d", code)
	}
	if code, _ := post("/stop", "open-sesame-please", ""); code != http.StatusOK {
		t.Errorf("POST /stop with the builder token: %d", code)
	}
	// With the builder token but nothing to build against: said plainly.
	if code, body := post("/build", "open-sesame-please", ""); code != http.StatusConflict || !strings.Contains(body, "MINECRAFT_ADMIN_URL is not set") {
		t.Errorf("POST /build with no server set: %d %s", code, body)
	}
}
