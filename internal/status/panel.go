// Package status reports provider metadata for explicitly configured models.
package status

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/VolkovDani/models-configurator/internal/manager"
)

//go:embed panel.html
var htmlSource string
var page = newPanelTemplate("panel", htmlSource, nil)

type row struct {
	Name     string `json:"name"`
	ID       string `json:"id"`
	Model    string `json:"model"`
	Provider string `json:"provider"`
	Role     string `json:"role"`
	State
}

type snapshot struct {
	CheckedAt time.Time `json:"checked_at"`
	Models    []row     `json:"models"`
}

type flight struct {
	done   chan struct{}
	result snapshot
}

type panel struct {
	cfg       manager.Config
	panelRoot string
	mu        sync.Mutex
	pending   *flight
}

func New(cfg manager.Config, panelRoot string) http.Handler {
	return &panel{cfg: cfg, panelRoot: cmp.Or(panelRoot, "./")}
}

func (p *panel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" && r.URL.Path != "/status" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	p.mu.Lock()
	f := p.pending
	if f == nil {
		f = &flight{done: make(chan struct{})}
		p.pending = f
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			defer cancel()
			f.result = collect(ctx, p.cfg)
			p.mu.Lock()
			p.pending = nil
			close(f.done)
			p.mu.Unlock()
		}()
	}
	p.mu.Unlock()
	select {
	case <-r.Context().Done():
		return
	case <-f.done:
	}
	if r.URL.Path == "/status" {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(f.result)
		return
	}
	words := localize(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Language", words.Lang)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	page.Execute(w, view{snapshot: f.result, locale: words, PanelRoot: p.panelRoot})
}

func collect(ctx context.Context, cfg manager.Config) snapshot {
	rows := make([]row, len(cfg.Models))
	groups := make(map[endpoint][]int)
	for j, m := range cfg.Models {
		e := endpoint{provider: m.Provider, base: strings.TrimRight(m.BaseURL, "/"), keyEnv: m.KeyEnv}
		groups[e] = append(groups[e], j)
		rows[j] = row{Name: m.Name, ID: m.ID(), Model: m.Model, Provider: m.Provider, Role: m.Role}
	}
	jobs := make(chan endpoint, len(groups))
	for e := range groups {
		jobs <- e
	}
	close(jobs)
	var wg sync.WaitGroup
	for range min(4, len(groups)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for e := range jobs {
				result := inventory{provider: e.provider, reachability: "unchecked"}
				if ctx.Err() == nil {
					result = probe(ctx, e)
				}
				for _, j := range groups[e] {
					m := cfg.Models[j]
					rows[j].State = result.state(m.Model, m.Digest)
				}
			}
		}()
	}
	wg.Wait()
	return snapshot{CheckedAt: time.Now().UTC(), Models: rows}
}

type view struct {
	snapshot
	locale
	PanelRoot string
}

func (v view) Flag(value *bool) string {
	if value == nil {
		return v.Label("unknown")
	}
	if *value {
		return v.Label("yes")
	}
	return v.Label("no")
}
func (v view) Timestamp() string { return v.CheckedAt.Format(time.RFC3339) }
