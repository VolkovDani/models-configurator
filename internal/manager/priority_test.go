package manager

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/url"
	"testing"
	"testing/synctest"
	"time"
)

func TestPriorityOrderAndGroupPin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDispatcher(1)
		if err := d.acquire(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		started := make(chan string, 5)
		enqueue := func(category, operation string) {
			go func() {
				r := httptest.NewRequest("POST", "/", nil)
				r.Header.Set("X-Request-Category", category)
				d.run(httptest.NewRecorder(), r, provider{model: Model{Name: category}}, operation, func(context.Context) (any, error) {
					started <- category
					return nil, nil
				})
			}()
			synctest.Wait()
		}
		enqueue("requirement_analysis", "chat")
		enqueue("classification_explanation", "chat")
		enqueue("assistant", "chat")
		enqueue("semantic_search", "embeddings")
		d.release("")
		for _, want := range []string{"semantic_search", "classification_explanation", "assistant", "requirement_analysis"} {
			if got := <-started; got != want {
				t.Fatalf("got %s want %s", got, want)
			}
		}
		synctest.Wait()
		for _, name := range []string{"a", "a", "b"} {
			r := httptest.NewRequest("POST", "/", nil)
			r.Header.Set("X-Request-Group", "1234567890abcdef1234567890abcdef")
			w := httptest.NewRecorder()
			d.run(w, r, provider{model: Model{Name: name}}, "chat", func(context.Context) (any, error) { return nil, nil })
			if (name == "b") != (w.Code == 409) {
				t.Fatalf("model %s status %d", name, w.Code)
			}
		}
	})
}

func TestPriorityAging(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDispatcher(1)
		d.acquire(t.Context(), "")
		order := make(chan string, 3)
		for _, op := range []string{"requirement_analysis", "assistant", "embeddings"} {
			go func() {
				r := httptest.NewRequest("POST", "/", nil)
				r.Header.Set("X-Request-Category", op)
				operation := "chat"
				if op == "embeddings" {
					operation = op
				}
				d.run(httptest.NewRecorder(), r, provider{}, operation, func(context.Context) (any, error) { order <- op; return nil, nil })
			}()
			synctest.Wait()
			if op == "requirement_analysis" {
				time.Sleep(90 * time.Second)
			}
		}
		d.release("")
		if <-order != "embeddings" || <-order != "requirement_analysis" {
			t.Fatal("aging must stay below embeddings and beat new interactive traffic")
		}
	})
}

func TestSchedulingMetadata(t *testing.T) {
	for _, tc := range []struct {
		operation, category, priority string
		want                          int
	}{
		{"chat", "embeddings", "", 0}, {"chat", "chat", "100", 0}, {"chat", "", "95", 95},
		{"chat", "process_graph", "90", 60}, {"chat", "classification_explanation", "", 80},
		{"chat_token_count", "process_graph", "", 60}, {"decision", "representation_classification", "", 40},
		{"decision", "semantic_classification", "", 40}, {"decision", "pair_preclassification", "", 20},
		{"decision", "process_graph", "", 0}, {"chat", "unknown", "", 0},
		{"embeddings", "semantic_search", "1", 100}, {"bge_encode", "", "", 100}, {"bge_encode", "requirement_indexing", "", 100},
	} {
		r := httptest.NewRequest("POST", "/", nil)
		r.Header.Set("X-Request-Category", tc.category)
		r.Header.Set("X-Request-Priority", tc.priority)
		info, ok := metadata(r, "model", tc.operation)
		if ok != (tc.want != 0) {
			t.Fatalf("%+v allowed=%t", tc, ok)
		}
		if ok {
			d := newDispatcher(1)
			job := &waiter{info: info}
			if err := d.admit(t.Context(), job); err != nil || job.info.Priority != tc.want {
				t.Fatalf("%+v got %d err %v", tc, job.info.Priority, err)
			}
		}
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Add("X-Request-Group", "untrusted data")
	if _, ok := metadata(r, "m", "chat"); ok {
		t.Fatal("accepted arbitrary group text")
	}
	r.Header.Add("X-Request-Group", "1234567890abcdef1234567890abcdef")
	if _, ok := metadata(r, "m", "chat"); ok {
		t.Fatal("accepted duplicate group")
	}
}

func TestQueueReservedCapacityAndLiveSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDispatcher(1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		d.acquire(ctx, "")
		add := func(category string) {
			go func() { d.admit(ctx, &waiter{info: requestInfo{Category: category}}) }()
			synctest.Wait()
		}
		for range 120 {
			add("requirement_analysis")
		}
		for range 6 {
			add("assistant")
		}
		for range 2 {
			add("embeddings")
		}
		data, _ := d.live()
		if len(data.Requests) != 129 || data.Requests[0].State != "running" || data.Requests[1].Priority != 100 || data.Requests[3].Priority != 80 {
			t.Fatal("reservation or sorting failed")
		}
		if err := d.admit(ctx, &waiter{info: requestInfo{Category: "embeddings"}}); err != errQueueFull {
			t.Fatal(err)
		}
		cancel()
		synctest.Wait()
		if len(d.waiting) != 0 {
			t.Fatal("leaked waiting jobs")
		}
	})
}

func TestQueueStatsIncludeDroppedRequestsWithoutInflatingExecutionTime(t *testing.T) {
	d := newDispatcher(1)
	for i := 1; i <= 19; i++ {
		d.observe(sample{category: "assistant", wait: int64(i), duration: 40, outcome: "succeeded", input: 10, output: 2})
	}
	d.observe(sample{category: "assistant", wait: 20, duration: -1, outcome: "canceled"})
	d.observe(sample{category: "process_graph", wait: 1, duration: 20, outcome: "failed"})
	w := httptest.NewRecorder()
	d.dashboard(w, nil)
	var data snapshot
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Stats) != 2 || data.Stats[1].Errors != 1 {
		t.Fatal(data.Stats)
	}
	a := data.Stats[0]
	if a.Count != 20 || a.P95Wait != 19 || a.AvgDuration != 40 || a.Canceled != 1 || a.Errors != 0 || a.Input != 190 || a.Output != 38 {
		t.Fatal(a)
	}
}

func TestChatTransportDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		cause error
		want  string
	}{
		{context.Canceled, "request_canceled"},
		{context.DeadlineExceeded, "upstream_timeout"},
		{io.ErrUnexpectedEOF, "upstream_transport_error"},
	} {
		_, reason, _ := chatFailureDetails(&url.Error{Op: "Post", URL: "http://example.test", Err: tc.cause})
		if reason != tc.want {
			t.Errorf("%v reported as %s", tc.cause, reason)
		}
	}
}
