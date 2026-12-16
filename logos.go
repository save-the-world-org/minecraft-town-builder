package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The Darkshift goat, from Darkshift's brand kit: the white sign, scaled down
// and otherwise as the kit has it.
//
//go:embed assets/darkshift-goat.png
var goatPNG []byte

// tool is one monument of the ring: a name, where its logo is fetched from,
// and the colour of the signboard it gets when there is no logo.
type tool struct {
	Name  string `json:"name"`
	URL   string `json:"url,omitempty"`   // a PNG; empty for a signboard
	Color string `json:"color,omitempty"` // a dye colour, such as light_blue
}

// The tools Darkshift builds Infrared on. Each logo belongs to its project
// and is fetched from that project's own artwork when the service starts:
// none of them is in this repository. LOGOS replaces the list.
var defaultTools = []tool{
	{"Kubernetes", "https://raw.githubusercontent.com/cncf/artwork/main/projects/kubernetes/icon/color/kubernetes-icon-color.png", "blue"},
	{"Argo CD", "https://raw.githubusercontent.com/cncf/artwork/main/projects/argo/icon/color/argo-icon-color.png", "orange"},
	{"Substrate", "https://raw.githubusercontent.com/agent-substrate/substrate/main/logo/ate-logo.png", "purple"},
	{"Gitea", "https://raw.githubusercontent.com/go-gitea/gitea/main/public/assets/img/logo.png", "green"},
	{"OpenTofu", "https://raw.githubusercontent.com/cncf/artwork/main/projects/opentofu/icon/color/opentofu-icon-color.png", "yellow"},
	{"Cloudflare", "https://raw.githubusercontent.com/cloudflare/cloudflare-docs/production/public/favicon.png", "orange"},
	{"Envoy", "https://raw.githubusercontent.com/cncf/artwork/main/projects/envoy/icon/color/envoy-icon-color.png", "magenta"},
	{"PostgreSQL", "https://www.postgresql.org/media/img/about/press/elephant.png", "light_blue"},
}

const (
	maxTools    = 8       // more do not fit on the ring
	maxName     = 13      // letters that fit on a plinth
	maxLogoSize = 8 << 20 // bytes of a fetched PNG
	maxLogoSide = 4096    // pixels
	fetchWithin = 20 * time.Second
)

// parseTools reads LOGOS: a JSON list of tools. Empty means the default list.
func parseTools(raw string) ([]tool, error) {
	if strings.TrimSpace(raw) == "" {
		return defaultTools, nil
	}
	var tools []tool
	if err := json.Unmarshal([]byte(raw), &tools); err != nil {
		return nil, fmt.Errorf("LOGOS is not a JSON list of {\"name\", \"url\", \"color\"}: %v", err)
	}
	if len(tools) < 1 || len(tools) > maxTools {
		return nil, fmt.Errorf("LOGOS names %d monuments: the ring holds 1 to %d", len(tools), maxTools)
	}
	for i, t := range tools {
		tools[i].Name = strings.TrimSpace(t.Name)
		if n := utf8.RuneCountInString(tools[i].Name); n < 1 || n > maxName {
			return nil, fmt.Errorf("LOGOS: the name %q must be 1 to %d characters", t.Name, maxName)
		}
		if t.URL != "" {
			if u, err := url.Parse(t.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				return nil, fmt.Errorf("LOGOS: the url of %s is not an http or https address", t.Name)
			}
		}
		if _, ok := concreteID(t.Color); t.Color != "" && !ok {
			return nil, fmt.Errorf("LOGOS: the color of %s is %q, not one of %s", t.Name, t.Color, strings.Join(concretes, ", "))
		}
	}
	return tools, nil
}

// logos fetches the tools' PNGs and keeps each one it got in memory.
type logos struct {
	client *http.Client
	mu     sync.Mutex
	got    map[string]image.Image
}

func newLogos() *logos {
	return &logos{client: &http.Client{Timeout: fetchWithin}, got: map[string]image.Image{}}
}

// fetch returns the PNG at an address, from memory when it was fetched before.
func (l *logos) fetch(ctx context.Context, address string) (image.Image, error) {
	l.mu.Lock()
	img, ok := l.got[address]
	l.mu.Unlock()
	if ok {
		return img, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "minecraft-town-builder")
	resp, err := l.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the address answered %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLogoSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxLogoSize {
		return nil, errors.New("the file is larger than 8 MB")
	}
	img, err = decodePNG(raw)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	l.got[address] = img
	l.mu.Unlock()
	return img, nil
}

// decodePNG reads a PNG, and refuses one too large to hold in memory.
func decodePNG(raw []byte) (image.Image, error) {
	head, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("the file is not a PNG")
	}
	if head.Width > maxLogoSide || head.Height > maxLogoSide {
		return nil, fmt.Errorf("the image is %d by %d pixels: at most %d a side", head.Width, head.Height, maxLogoSide)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("the file is not a PNG")
	}
	return img, nil
}

// art is a tool's monument: its logo in blocks, or its name on a signboard
// when it has no logo or the logo could not be fetched.
func (l *logos) art(ctx context.Context, t tool) art {
	ground, ok := concreteID(t.Color)
	if !ok {
		ground, _ = concreteID("gray")
	}
	letters := art{grid: board(t.Name, toolWidth, toolHeight, ground), source: "block letters"}
	if t.URL == "" {
		return letters
	}
	img, err := l.fetch(ctx, t.URL)
	if err == nil {
		if g := imageGrid(img, toolWidth, toolHeight); g.count() > 0 {
			return art{grid: g, source: t.URL}
		}
		err = errors.New("the image is all transparent")
	}
	letters.note = sentence(fmt.Sprintf("the logo could not be fetched from %s: %v", t.URL, err))
	return letters
}

// all is every tool's art, fetched side by side, in the tools' order.
func (l *logos) all(ctx context.Context, tools []tool) []art {
	out := make([]art, len(tools))
	var wg sync.WaitGroup
	for i, t := range tools {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i] = l.art(ctx, t)
		}()
	}
	wg.Wait()
	return out
}

// goatArt is the goat at the size it is built.
func goatArt() art {
	img, err := decodePNG(goatPNG)
	if err != nil {
		panic("assets/darkshift-goat.png: " + err.Error())
	}
	return art{grid: imageGrid(img, 2*goatHeight, goatHeight), source: "Darkshift's brand kit"}
}
