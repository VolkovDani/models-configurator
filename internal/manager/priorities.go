package manager

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var defaultPriorities = map[string]int{
	"embeddings":                    100,
	"requirement_indexing":          100,
	"semantic_search":               100,
	"analysis_preparation":          100,
	"reindexing":                    100,
	"test_case_search":              100,
	"assistant":                     80,
	"classification_explanation":    80,
	"chat":                          60,
	"process_graph":                 60,
	"test_case_generation":          60,
	"test_case_impact":              60,
	"glossary_definition":           60,
	"decision":                      40,
	"requirement_summary":           40,
	"semantic_classification":       40,
	"representation_classification": 40,
	"pair_preclassification":        20,
	"requirement_analysis":          20,
}

type requestInfo struct {
	Model      string `json:"model"`
	Operation  string `json:"operation"`
	Category   string `json:"category"`
	Source     string `json:"source"`
	Group      string `json:"group"`
	Priority   int    `json:"priority"`
	State      string `json:"state"`
	WaitMS     int64  `json:"wait_ms"`
	DurationMS int64  `json:"duration_ms"`
}

var validGroup = regexp.MustCompile(`^([a-f0-9]{32}|[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12})$`)
var validSource = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

func metadata(r *http.Request, model, operation string) (requestInfo, bool) {
	h := r.Header
	info := requestInfo{Model: model, Operation: operation, Category: h.Get("X-Request-Category"), Source: h.Get("X-Request-Source"), Group: h.Get("X-Request-Group")}
	for _, key := range []string{"X-Request-Category", "X-Request-Source", "X-Request-Group", "X-Request-Priority"} {
		if len(h.Values(key)) > 1 {
			return info, false
		}
	}
	if info.Group != "" && !validGroup.MatchString(info.Group) || info.Source != "" && !validSource.MatchString(info.Source) {
		return info, false
	}
	role := operation
	switch operation {
	case bgeOperation:
		role = embeddingsOperation
	case tokenCountOperation:
		role = chatOperation
	}
	if info.Category == "" {
		info.Category = role
	}
	categoryRole := chatOperation
	switch info.Category {
	case "semantic_classification", "representation_classification", "pair_preclassification", "decision":
		categoryRole = decisionOperation
	default:
		if defaultPriorities[info.Category] == 100 {
			categoryRole = embeddingsOperation
		}
	}
	if defaultPriorities[info.Category] == 0 || role != categoryRole {
		return info, false
	}
	// Named operations follow the operator's policy. Legacy clients without
	// categories may set a priority, but cannot claim the embedding tier.
	if raw := h.Get("X-Request-Priority"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 || n == 100 && role != embeddingsOperation {
			return info, false
		}
		if role != embeddingsOperation && h.Get("X-Request-Category") == "" {
			info.Priority = n
		}
	}
	return info, true
}

type policy struct {
	Priorities map[string]int `json:"priorities"`
}

func (p policy) valid() bool {
	if len(p.Priorities) != len(defaultPriorities) {
		return false
	}
	for k, base := range defaultPriorities {
		v := p.Priorities[k]
		if base == 100 && v != 100 || base != 100 && (v < 1 || v >= 100) {
			return false
		}
	}
	return true
}

func (d *dispatcher) loadPolicy(path string) error {
	d.priorityPath = path
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var p policy
	if decodeStrict(data, &p) != nil || !p.valid() {
		return errors.New("invalid queue priorities")
	}
	d.priorities = p.Priorities
	return nil
}

func savePolicy(path string, p policy) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".priorities-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(p)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (d *dispatcher) updatePriorities(w http.ResponseWriter, r *http.Request) {
	var p policy
	if !strings.EqualFold(strings.TrimSpace(strings.SplitN(r.Header.Get("Content-Type"), ";", 2)[0]), "application/json") {
		fail(w, 415, "expected JSON")
		return
	}
	if !readInput(w, r, &p) {
		return
	}
	if !p.valid() {
		fail(w, 400, "invalid queue priorities")
		return
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	if d.priorityPath != "" {
		if err := savePolicy(d.priorityPath, p); err != nil {
			fail(w, 500, "could not save priorities")
			return
		}
	}
	d.mu.Lock()
	d.priorities = p.Priorities
	d.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}
