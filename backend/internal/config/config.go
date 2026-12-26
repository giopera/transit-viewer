// Package config reads the runtime configuration from environment variables.
package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	DatabaseURL string
	DataDir     string

	// Timetable feeds. The list with the trust flags is built in
	// (internal/feeds/feeds.json); FeedsFile replaces parts of it.
	FeedsFile     string
	RefreshHour   int            // local hour of the nightly refresh
	Location      *time.Location // of RefreshHour
	FeedsPerNight int
	FeedPause     time.Duration // between two downloads
	Bootstrap     bool          // load the feeds never loaded before at once, not in the nightly rotation
	BusOneClient  string        // X-BusOne-Client: application and contact
	BusOneUse     string        // X-BusOne-Use: personal, nonprofit or commercial

	// OpenStreetMap data comes from the OSM updater (github.com/giopera/osm-updater).
	UpdaterURL       string
	UpdaterToken     string
	OSMFeedName      string
	RegisterInterval time.Duration

	BuildMinInterval time.Duration

	// API
	CORSOrigins    string
	APIMaxFeatures int
	ListenAddr     string
	SiteURL        string // links in the Atom feed

	UserAgent string
}

func env(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(name string, def int) int {
	v := env(name, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		panic("invalid " + name + ": " + v)
	}
	return n
}

func seconds(name string, def int) time.Duration {
	return time.Duration(envInt(name, def)) * time.Second
}

func Load() *Config {
	loc, err := time.LoadLocation(env("TIMEZONE", "Europe/Rome"))
	if err != nil {
		panic("invalid TIMEZONE: " + err.Error())
	}
	return &Config{
		DatabaseURL: env("DATABASE_URL", "postgresql://transit:transit@localhost:5432/transit"),
		DataDir:     env("DATA_DIR", "/data"),

		FeedsFile:     env("FEEDS_FILE", ""),
		RefreshHour:   envInt("REFRESH_HOUR", 3),
		Location:      loc,
		FeedsPerNight: envInt("FEEDS_PER_NIGHT", 12),
		FeedPause:     seconds("FEED_PAUSE", 20),
		Bootstrap:     env("BOOTSTRAP", "true") != "false",
		BusOneClient:  env("BUSONE_CLIENT", "transit-viewer"),
		BusOneUse:     env("BUSONE_USE", "personal"),

		UpdaterURL:       env("UPDATER_URL", "http://osm-updater:8000"),
		UpdaterToken:     env("UPDATER_TOKEN", ""),
		OSMFeedName:      env("OSM_FEED_NAME", "transit_routes"),
		RegisterInterval: seconds("FEED_REGISTER_INTERVAL", 3600),

		BuildMinInterval: seconds("BUILD_MIN_INTERVAL", 3600),

		CORSOrigins:    env("CORS_ORIGINS", "https://transit.giope.re,http://localhost:5173,http://localhost:8000"),
		APIMaxFeatures: envInt("API_MAX_FEATURES", 3000),
		ListenAddr:     env("LISTEN_ADDR", ":8000"),
		SiteURL:        strings.TrimRight(env("SITE_URL", "https://transit.giope.re"), "/"),

		UserAgent: env("USER_AGENT", "transit-viewer/0.1"),
	}
}
