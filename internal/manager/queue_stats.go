package manager

import (
	"cmp"
	"net/http"
	"slices"
	"time"
)

type sample struct {
	category, outcome string
	wait, duration    int64
	input, output     int
}

type categoryStats struct {
	Category    string `json:"category"`
	Count       int    `json:"count"`
	Errors      int    `json:"errors"`
	Canceled    int    `json:"canceled"`
	AvgWait     int64  `json:"avg_wait_ms"`
	P95Wait     int64  `json:"p95_wait_ms"`
	AvgDuration int64  `json:"avg_duration_ms"`
	P95Duration int64  `json:"p95_duration_ms"`
	Input       int64  `json:"input_tokens"`
	Output      int64  `json:"output_tokens"`
	Groups      int    `json:"active_groups"`
}

type snapshot struct {
	Requests   []requestInfo   `json:"requests"`
	Priorities map[string]int  `json:"priorities"`
	Stats      []categoryStats `json:"stats"`
}

// Only keep bounded, content-free samples. Compute percentiles outside the
// dispatcher lock so the dashboard cannot stall admission during sorting.
func (d *dispatcher) observe(s sample) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.samples) < 10000 {
		d.samples = append(d.samples, s)
		return
	}
	d.samples[d.next] = s
	d.next = (d.next + 1) % len(d.samples)
}

func (d *dispatcher) live() (snapshot, []sample) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	data := snapshot{Requests: []requestInfo{}, Stats: []categoryStats{}, Priorities: d.priorities}
	for _, w := range d.running {
		v := w.info
		v.State = "running"
		v.WaitMS = w.started.Sub(w.queued).Milliseconds()
		v.DurationMS = now.Sub(w.started).Milliseconds()
		data.Requests = append(data.Requests, v)
	}
	for _, w := range d.waiting {
		v := w.info
		v.State = "waiting"
		v.WaitMS = now.Sub(w.queued).Milliseconds()
		v.Priority = w.score(now)
		data.Requests = append(data.Requests, v)
	}
	slices.SortStableFunc(data.Requests[len(d.running):], func(a, b requestInfo) int { return cmp.Compare(b.Priority, a.Priority) })
	return data, slices.Clone(d.samples)
}

func (d *dispatcher) dashboard(w http.ResponseWriter, _ *http.Request) {
	data, samples := d.live()
	type bucket struct {
		categoryStats
		groups           map[string]bool
		waits, durations []int64
	}
	buckets := map[string]*bucket{}
	get := func(key string) *bucket {
		if buckets[key] == nil {
			buckets[key] = &bucket{categoryStats: categoryStats{Category: key}, groups: map[string]bool{}}
		}
		return buckets[key]
	}
	for _, r := range data.Requests {
		b := get(r.Category)
		if r.Group != "" {
			b.groups[r.Group] = true
		}
	}
	for _, s := range samples {
		b := get(s.category)
		b.Count++
		switch s.outcome {
		case "canceled":
			b.Canceled++
		case "succeeded":
		default:
			b.Errors++
		}
		b.Input += int64(s.input)
		b.Output += int64(s.output)
		b.AvgWait += s.wait
		b.waits = append(b.waits, s.wait)
		if s.duration >= 0 {
			b.AvgDuration += s.duration
			b.durations = append(b.durations, s.duration)
		}
	}
	for _, b := range buckets {
		b.Groups = len(b.groups)
		if n := len(b.waits); n > 0 {
			slices.Sort(b.waits)
			b.AvgWait /= int64(n)
			b.P95Wait = b.waits[(95*n-1)/100]
		}
		if n := len(b.durations); n > 0 {
			slices.Sort(b.durations)
			b.AvgDuration /= int64(n)
			b.P95Duration = b.durations[(95*n-1)/100]
		}
		data.Stats = append(data.Stats, b.categoryStats)
	}
	slices.SortFunc(data.Stats, func(a, b categoryStats) int { return cmp.Compare(a.Category, b.Category) })
	writeJSON(w, 200, data)
}
