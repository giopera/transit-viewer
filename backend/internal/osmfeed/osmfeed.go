// Package osmfeed follows the public transport objects kept by the OSM updater.
//
// This program does not download OpenStreetMap data itself. It asks the OSM
// updater (github.com/giopera/osm-updater, on the same Docker network) to track
// routes and stops, with the members of the relations, and reads them from the
// updater's PostGIS. The updater advances data_version whenever one of these
// objects changes: a new value means that the checks must run again.
package osmfeed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/giopera/transit-viewer/backend/internal/config"
	"github.com/giopera/transit-viewer/backend/internal/db"
	"github.com/giopera/transit-viewer/backend/internal/netx"
)

// Filters are the OSM objects needed.
var Filters = []string{
	"r/route=bus,trolleybus,tram,light_rail,subway,train,ferry,funicular,monorail,share_taxi",
	"r/route_master",
	"nwr/public_transport=platform,stop_position,station",
	"nwr/highway=bus_stop",
	"nwr/railway=tram_stop,station,halt,platform",
	"nwr/amenity=ferry_terminal,bus_station",
}

// Register creates (or confirms) the subscription with the updater's control
// API. Idempotent.
func Register(ctx context.Context, cfg *config.Config) error {
	body, _ := json.Marshal(map[string]any{"filters": Filters, "members": true, "description": "Public transport relations compared with the operators' timetables"})
	u := strings.TrimRight(cfg.UpdaterURL, "/") + "/v1/subscriptions/" + cfg.OSMFeedName
	req, err := http.NewRequestWithContext(ctx, "PUT", u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.UpdaterToken != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.UpdaterToken)
	}
	resp, err := netx.Client(cfg.UserAgent, 30*time.Second).Do(req)
	if err != nil {
		return err
	}
	if err := netx.Check(resp); err != nil {
		return err
	}
	defer resp.Body.Close()
	var sub struct {
		Status  string `json:"status"`
		Members bool   `json:"members"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&sub); err != nil {
		return err
	}
	if !sub.Members {
		return errors.New("the OSM updater does not track the members of relations: version 0.5.0 or later is needed")
	}
	slog.Info("OSM feed registered with the updater", "status", sub.Status)
	return nil
}

// State of the feed.
type State struct {
	Status      string `json:"status"` // backfill, catching_up, ready; empty when not registered
	DataVersion int64  `json:"data_version"`
	Timestamp   string `json:"timestamp,omitempty"` // of the OSM data
}

// Read returns the state of the feed.
func Read(ctx context.Context, q db.Querier, cfg *config.Config) (State, error) {
	var s State
	err := q.QueryRow(ctx, "SELECT status, data_version FROM osmu.subscription WHERE name = $1", cfg.OSMFeedName).Scan(&s.Status, &s.DataVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return State{}, nil
	}
	if err != nil {
		return State{}, err
	}
	var ts *string
	err = q.QueryRow(ctx, "SELECT value->>'timestamp' FROM osmu.state WHERE key = 'replication'").Scan(&ts)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return State{}, err
	}
	if ts != nil {
		s.Timestamp = *ts
	}
	return s, nil
}
