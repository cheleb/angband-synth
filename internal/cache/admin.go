package cache

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"time"
)

// Admin is the admin API (decision 9). It listens on its own port, which the gateway never routes: people reach it
// through the API server's service proxy, so Kubernetes RBAC (Role angband-cache-admin) decides who may.
//
//	GET    /entries?prefix=<host>/<path>&limit=N  the entries under a prefix (default limit 1000)
//	DELETE /entries?prefix=<host>/<path>          removes them; an empty prefix needs all=true
//	GET    /stats                                 size, entries, and counts since start
//	GET    /healthz                               200 while serving
type Admin struct {
	store *Store
	cfg   *Config
	stats *Stats
	log   *slog.Logger
}

func NewAdmin(store *Store, cfg *Config, stats *Stats, log *slog.Logger) *Admin {
	return &Admin{store: store, cfg: cfg, stats: stats, log: log}
}

// ListResponse is GET /entries' answer.
type ListResponse struct {
	Entries   []Entry `json:"entries"`
	Truncated bool    `json:"truncated"`
}

// DeleteResponse is DELETE /entries' answer.
type DeleteResponse struct {
	Removed int   `json:"removed"`
	Bytes   int64 `json:"bytes"`
}

// StatsResponse is GET /stats' answer. The counts are since this process started.
type StatsResponse struct {
	Hosts         []string         `json:"hosts"` // the hosts it serves (cache: true); external backends aren't here
	Bytes         int64            `json:"bytes"`
	MaxBytes      int64            `json:"maxBytes"`
	Entries       int              `json:"entries"`
	Requests      map[string]int64 `json:"requests"` // by result: hit, miss, revalidated, stale, passed, refused, error
	UpstreamBytes int64            `json:"upstreamBytes"`
	Evictions     int64            `json:"evictions"`
	Since         time.Time        `json:"since"`
}

func (a *Admin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case r.URL.Path == "/healthz" && r.Method == http.MethodGet:
		w.Write([]byte("ok\n"))

	case r.URL.Path == "/stats" && r.Method == http.MethodGet:
		b, n := a.store.Usage()
		hosts := make([]string, 0, len(a.cfg.Hosts))
		for h := range a.cfg.Hosts {
			hosts = append(hosts, h)
		}
		sort.Strings(hosts)
		writeJSON(w, StatsResponse{Hosts: hosts, Bytes: b, MaxBytes: a.cfg.MaxBytes, Entries: n, Requests: a.stats.Requests(),
			UpstreamBytes: a.stats.upstreamBytes.Load(), Evictions: a.stats.evictions.Load(), Since: a.stats.since})

	case r.URL.Path == "/entries" && r.Method == http.MethodGet:
		limit := 1000
		if v := q.Get("limit"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				http.Error(w, "limit: a number, 0 for all", http.StatusBadRequest)
				return
			}
			limit = n
		}
		es, more := a.store.List(q.Get("prefix"), limit)
		if es == nil {
			es = []Entry{}
		}
		writeJSON(w, ListResponse{Entries: es, Truncated: more})

	case r.URL.Path == "/entries" && r.Method == http.MethodDelete:
		prefix := q.Get("prefix")
		if prefix == "" && q.Get("all") != "true" {
			http.Error(w, "an empty prefix wipes the whole cache: add all=true", http.StatusBadRequest)
			return
		}
		n, b := a.store.Delete(prefix)
		a.log.Warn("wiped", "prefix", prefix, "removed", n, "bytes", b)
		writeJSON(w, DeleteResponse{Removed: n, Bytes: b})

	case r.URL.Path == "/entries" || r.URL.Path == "/stats" || r.URL.Path == "/healthz":
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
