package llm

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestDiscover(t *testing.T) {
	openai := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[{"id":"qwen"}]}`)
	})
	ollama := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"models":[{"name":"llava"}]}`)
	})
	// A closed port stands for a server that is not running.
	dead := newServer(t, func(w http.ResponseWriter, r *http.Request) {})
	deadURL := dead.URL
	dead.Close()

	found := Discover(context.Background(), DiscoverOptions{
		Candidates: []Candidate{
			{BaseURL: ollama.URL, Kind: KindOllama},
			{BaseURL: deadURL, Kind: KindOpenAI},
			{BaseURL: openai.URL, Kind: KindOpenAI},
		},
		Timeout: time.Second,
	})
	if len(found) != 2 {
		t.Fatalf("found = %+v", found)
	}
	if found[0].Kind != KindOllama || found[0].BaseURL != ollama.URL || found[0].Models[0] != "llava" {
		t.Errorf("first = %+v", found[0])
	}
	if found[1].Kind != KindOpenAI || found[1].Models[0] != "qwen" {
		t.Errorf("second = %+v", found[1])
	}
}

func TestDiscoverTimeout(t *testing.T) {
	release := make(chan struct{})
	slow := newServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	})
	defer close(release)
	start := time.Now()
	found := Discover(context.Background(), DiscoverOptions{
		Candidates: []Candidate{{BaseURL: slow.URL, Kind: KindOpenAI}},
		Timeout:    50 * time.Millisecond,
	})
	if len(found) != 0 {
		t.Fatalf("found = %+v", found)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("discovery took %v", time.Since(start))
	}
}

func TestDiscoverRejectsLANWithoutPermission(t *testing.T) {
	found := Discover(context.Background(), DiscoverOptions{
		Candidates: []Candidate{{BaseURL: "http://192.168.1.10:8080", Kind: KindOpenAI}},
		Timeout:    50 * time.Millisecond,
	})
	if len(found) != 0 {
		t.Fatalf("found = %+v", found)
	}
}
