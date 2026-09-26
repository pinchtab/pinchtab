package activity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestFilterFromRequest_ClampsLimit(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/activity?limit=500000", nil)

	filter, err := filterFromRequest(req, "")
	if err != nil {
		t.Fatalf("filterFromRequest: %v", err)
	}
	if filter.Limit != maxQueryLimit {
		t.Fatalf("Limit = %d, want %d", filter.Limit, maxQueryLimit)
	}
}

func TestFilterFromRequest_ParsesAgentID(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/activity?agentId=cli", nil)

	filter, err := filterFromRequest(req, "")
	if err != nil {
		t.Fatalf("filterFromRequest: %v", err)
	}
	if filter.AgentID != "cli" {
		t.Fatalf("AgentID = %q, want cli", filter.AgentID)
	}
}

func TestFilterFromRequest_RejectsInvalidLimit(t *testing.T) {
	req := httptest.NewRequest("GET", "/api/activity?limit=0", nil)

	_, err := filterFromRequest(req, "")
	if err == nil {
		t.Fatal("expected error for invalid limit")
	}
}

func TestActivityAPIAllTrueWidensToEveryRecorder(t *testing.T) {
	dir := t.TempDir()
	mine := recorderOn(t, dir, "127.0.0.1:9895")
	if err := recorderOn(t, dir, "127.0.0.1:9893").Record(Event{Source: "bridge", Method: "GET", Path: "/text"}); err != nil {
		t.Fatalf("Record: %v", err)
	}
	mux := http.NewServeMux()
	RegisterHandlers(mux, mine)

	count := func(query string) int {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/activity"+query, nil))
		var resp struct {
			Count int `json:"count"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode %s: %v (%s)", query, err, w.Body.String())
		}
		return resp.Count
	}
	if got := count(""); got != 0 {
		t.Fatalf("default view carries %d foreign events", got)
	}
	if got := count("?all=true"); got != 1 {
		t.Fatalf("all=true view carries %d events, want the foreign one", got)
	}
}

func TestActivityAPIAllTrueNamesEachRowsRecorder(t *testing.T) {
	dir := t.TempDir()
	mine := recorderOn(t, dir, "127.0.0.1:9895")
	legacy, err := NewStore(dir, 1)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	for _, r := range []struct {
		rec  Recorder
		path string
	}{
		{legacy, "/legacy"},
		{mine, "/tabs"},
		{recorderOn(t, dir, "127.0.0.1:9893"), "/text"},
	} {
		if err := r.rec.Record(Event{Source: "server", Method: "GET", Path: r.path}); err != nil {
			t.Fatalf("Record %s: %v", r.path, err)
		}
	}
	mux := http.NewServeMux()
	RegisterHandlers(mux, mine)

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/activity?all=true", nil))
	var resp struct {
		Events []map[string]any `json:"events"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (%s)", err, w.Body.String())
	}
	got := map[string]any{}
	for _, e := range resp.Events {
		got[e["path"].(string)] = e["recorder"]
	}
	want := map[string]any{"/legacy": nil, "/tabs": "127.0.0.1:9895", "/text": "127.0.0.1:9893"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("recorder per path = %v, want %v: each row names the server that recorded it and an unstamped row carries none", got, want)
	}
}
