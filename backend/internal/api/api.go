// Package api is the read-only HTTP API serving the results.
package api

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/giopera/transit-viewer/backend/internal/config"
	"github.com/giopera/transit-viewer/backend/internal/db"
	"github.com/giopera/transit-viewer/backend/internal/feeds"
)

// Version of the API, reported by / and /v1/status.
const Version = "0.2.1"

//go:embed openapi.json
var openapiJSON []byte

// Server serves the API.
type Server struct {
	cfg     *config.Config
	pool    *pgxpool.Pool
	feeds   []*feeds.Feed
	origins map[string]bool
	anyOrig bool
}

// New builds the handler.
func New(cfg *config.Config, pool *pgxpool.Pool, list []*feeds.Feed) http.Handler {
	s := &Server{cfg: cfg, pool: pool, feeds: list, origins: map[string]bool{}}
	for _, o := range strings.Split(cfg.CORSOrigins, ",") {
		if o = strings.TrimSpace(o); o == "*" {
			s.anyOrig = true
		} else if o != "" {
			s.origins[o] = true
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.root)
	mux.HandleFunc("GET /v1/routes", s.routes)
	mux.HandleFunc("GET /v1/routes/{id}", s.route)
	mux.HandleFunc("GET /v1/masters/{id}", s.master)
	mux.HandleFunc("GET /v1/lines", s.lines)
	mux.HandleFunc("GET /v1/list", s.list)
	mux.HandleFunc("GET /v1/feeds", s.listFeeds)
	mux.HandleFunc("GET /v1/changes.atom", s.changes)
	mux.HandleFunc("GET /v1/stats", s.stats)
	mux.HandleFunc("GET /v1/status", s.status)
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /docs", docs)
	mux.HandleFunc("GET /openapi.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write(openapiJSON)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		detail(w, r, http.StatusNotFound, "Not Found")
	})
	return s.cors(recoverer(mux))
}

// ---- helpers ---------------------------------------------------------------

func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		slog.Error("encoding response", "err", err)
		http.Error(w, `{"detail":"Internal Server Error"}`, http.StatusInternalServerError)
		return
	}
	body := bytes.TrimRight(buf.Bytes(), "\n")
	h := w.Header()
	h.Set("Content-Type", "application/json")
	if len(body) >= 1024 {
		h.Add("Vary", "Accept-Encoding")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			var z bytes.Buffer
			zw, _ := gzip.NewWriterLevel(&z, 6)
			zw.Write(body)
			zw.Close()
			body = z.Bytes()
			h.Set("Content-Encoding", "gzip")
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	w.Write(body)
}

func detail(w http.ResponseWriter, r *http.Request, status int, msg string) {
	writeJSON(w, r, status, map[string]string{"detail": msg})
}

// fail answers a database error: 503 when the database is unreachable.
func fail(w http.ResponseWriter, r *http.Request, err error) {
	if db.IsUnavailable(err) || errors.Is(err, context.DeadlineExceeded) {
		slog.Warn("database unavailable", "err", err)
		w.Header().Set("Retry-After", "30")
		detail(w, r, http.StatusServiceUnavailable, "database temporarily unavailable")
		return
	}
	slog.Error("request failed", "path", r.URL.Path, "err", err)
	detail(w, r, http.StatusInternalServerError, "Internal Server Error")
}

func recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				slog.Error("panic", "path", r.URL.Path, "err", v)
				detail(w, r, http.StatusInternalServerError, "Internal Server Error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// cors follows Starlette's CORSMiddleware with allow_methods=GET, allow_headers=*.
func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		allowed := origin != "" && (s.anyOrig || s.origins[origin])
		if r.Method == http.MethodOptions && origin != "" && r.Header.Get("Access-Control-Request-Method") != "" {
			h := w.Header()
			h.Set("Vary", "Origin")
			h.Set("Access-Control-Allow-Methods", "GET")
			h.Set("Access-Control-Max-Age", "86400")
			if rh := r.Header.Get("Access-Control-Request-Headers"); rh != "" {
				h.Set("Access-Control-Allow-Headers", rh)
			}
			if !allowed || r.Header.Get("Access-Control-Request-Method") != "GET" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte("Disallowed CORS method or origin"))
				return
			}
			if s.anyOrig {
				h.Set("Access-Control-Allow-Origin", "*")
			} else {
				h.Set("Access-Control-Allow-Origin", origin)
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Write([]byte("OK"))
			return
		}
		if allowed {
			if s.anyOrig {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Add("Vary", "Origin")
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) generation(ctx context.Context) (int, error) {
	var g *string
	err := s.pool.QueryRow(ctx, "SELECT value->>'generation' FROM kv_state WHERE key = 'build'").Scan(&g)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (g == nil || *g == "")) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(*g)
}

// cached sets ETag and Cache-Control and reports whether the client already
// has this generation of the response (then 304 has been written).
func cached(w http.ResponseWriter, r *http.Request, gen int) bool {
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%d|%s|%s", Version, gen, r.URL.RawQuery, r.URL.Path)))
	tag := `W/"` + hex.EncodeToString(sum[:])[:20] + `"`
	w.Header().Set("ETag", tag)
	w.Header().Set("Cache-Control", "public, max-age=60")
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	return false
}

func ctxTimeout(r *http.Request) (context.Context, context.CancelFunc) {
	return context.WithTimeout(r.Context(), 30*time.Second)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func intParam(r *http.Request, name string, def, lo, hi int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s must be an integer between %d and %d", name, lo, hi)
	}
	return n, nil
}
