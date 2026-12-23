package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"sync"
)

type row struct {
	ID     int `json:"id"`
	Bucket int `json:"bucket"` // coarse timestamp: four consecutive rows share it
	Rev    int `json:"rev"`    // grows on every creation and update
}

// demoStore is an in-memory collection, newest first.
type demoStore struct {
	mu   sync.Mutex
	last int
	rev  int
	rows []row
}

func newDemoStore(existing int) *demoStore {
	s := &demoStore{}
	for range existing {
		s.add()
	}
	return s
}

func (s *demoStore) add() row {
	s.last++
	s.rev++
	r := row{s.last, s.last / 4, s.rev}
	s.rows = slices.Insert(s.rows, 0, r)
	return r
}

// demoHandler serves one collection through four pagination strategies.
// offset: LIMIT/OFFSET. keyset: id < last id. tie: keyset over a non-unique column.
// recent: keyset over the update time, so an updated row jumps to the top.
// anchor: looks the cursor row up and restarts when it is gone.
func demoHandler(s *demoStore) http.Handler {
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("POST /items", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(w, s.add())
	})
	mux.HandleFunc("PATCH /items/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		id, _ := strconv.Atoi(r.PathValue("id"))
		i := slices.IndexFunc(s.rows, func(x row) bool { return x.ID == id })
		if i < 0 {
			http.NotFound(w, r)
			return
		}
		s.rev++
		s.rows[i].Rev = s.rev
		reply(w, s.rows[i])
	})
	mux.HandleFunc("DELETE /items/{id}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		id, _ := strconv.Atoi(r.PathValue("id"))
		i := slices.IndexFunc(s.rows, func(x row) bool { return x.ID == id })
		if i < 0 {
			http.NotFound(w, r)
			return
		}
		s.rows = slices.Delete(s.rows, i, i+1)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /{mode}/items", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		q := r.URL.Query()
		limit, _ := strconv.Atoi(q.Get("limit"))
		if limit < 1 || limit > 100 {
			limit = 20
		}
		mode := r.PathValue("mode")
		cursor, cerr := strconv.Atoi(q.Get("cursor"))
		start := 0
		rows := slices.Clone(s.rows)
		if mode == "recent" {
			slices.SortFunc(rows, func(a, b row) int { return b.Rev - a.Rev })
		}
		switch mode {
		case "offset":
			start, _ = strconv.Atoi(q.Get("offset"))
		case "keyset", "tie", "anchor", "recent":
			if cerr != nil {
				break
			}
			start = slices.IndexFunc(rows, func(x row) bool {
				switch mode {
				case "keyset":
					return x.ID < cursor
				case "recent":
					return x.Rev < cursor
				case "tie":
					return x.Bucket < cursor
				}
				return x.ID == cursor
			})
			if mode == "anchor" {
				start++ // row after the anchor, or 0 when the anchor is gone
			} else if start < 0 {
				start = len(rows)
			}
		default:
			http.NotFound(w, r)
			return
		}
		start = min(max(start, 0), len(rows))
		end := min(start+limit, len(rows))
		page := rows[start:end]
		if page == nil {
			page = []row{}
		}
		var next any
		if end < len(rows) && len(page) > 0 {
			next = page[len(page)-1].ID
			if mode == "tie" {
				next = page[len(page)-1].Bucket
			}
			if mode == "recent" {
				next = page[len(page)-1].Rev
			}
		}
		reply(w, map[string]any{"items": page, "next_cursor": next})
	})
	return mux
}
