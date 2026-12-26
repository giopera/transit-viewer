-- Transit schema. Idempotent: safe to run at every start. With the OSM updater's
-- database the tables go to the schema named like the login role (`transit`).

-- Checkpoints of the worker.
CREATE TABLE IF NOT EXISTS kv_state (
    key        text PRIMARY KEY,
    value      jsonb NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- What is known about each timetable feed. The timetable itself, reduced to
-- lines, stop sequences and stops, is a file in DATA_DIR/feeds.
CREATE TABLE IF NOT EXISTS feed (
    id         text PRIMARY KEY,
    checked_at timestamptz,          -- last time the source was asked
    loaded_at  timestamptz,          -- last time new data was read
    version    text,                 -- ETag or modification date at the source
    stats      jsonb,                -- lines, stops, stop sequences, validity
    reader     text,                 -- how the program read it: another value means it must be read again
    problems   jsonb,                -- what is wrong inside the feed
    audit      jsonb,                -- how it agrees with OSM, to set the trust flags
    error      text,
    failures   integer NOT NULL DEFAULT 0
);

-- One row per OSM route relation, and per line of a feed that OSM lacks.
-- Only the rows that changed are written, so `updated_at` is a real change.
CREATE TABLE IF NOT EXISTS result (
    id          text PRIMARY KEY,     -- r<relation id> or f:<feed>:<line id>
    mode        text NOT NULL,
    match       text NOT NULL,        -- same, differs, osm_only, feed_only, no_data
    health      text NOT NULL,        -- ok, info, warning, error; none for feed_only
    ref         text,
    name        text,
    operator    text,
    feed        text,
    osm_id      bigint,
    osm_version integer,
    geom        geometry(Point, 4326) NOT NULL,
    line        geometry(Geometry, 4326),
    codes       text[] NOT NULL,      -- codes of the issues
    issues      jsonb NOT NULL,       -- [{code, level, ...}]
    detail      jsonb NOT NULL,
    hash        text NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS result_geom_idx ON result USING gist (geom);
CREATE INDEX IF NOT EXISTS result_line_idx ON result USING gist (line);
CREATE INDEX IF NOT EXISTS result_feed_idx ON result (feed);
CREATE INDEX IF NOT EXISTS result_codes_idx ON result USING gin (codes);
CREATE INDEX IF NOT EXISTS result_osm_idx ON result (osm_id);

-- Version of the public transport scheme: v2 or v1 when the tag says so, v1 also when the
-- ways have a role for each direction, otherwise unset; null for feed_only.
ALTER TABLE result ADD COLUMN IF NOT EXISTS scheme text GENERATED ALWAYS AS (CASE
    WHEN osm_id IS NULL THEN NULL
    WHEN detail->'tags'->>'public_transport:version' = '2' THEN 'v2'
    WHEN detail->'tags'->>'public_transport:version' = '1' OR 'old_scheme' = ANY (codes) THEN 'v1'
    ELSE 'unset' END) STORED;

-- History of the problems found, for the Atom feed: when each appeared and went away.
CREATE TABLE IF NOT EXISTS finding (
    osm_id      bigint NOT NULL,
    code        text NOT NULL,
    level       text NOT NULL,
    first_seen  timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    baseline    boolean NOT NULL DEFAULT false, -- there since the first run: not news
    PRIMARY KEY (osm_id, code)
);
CREATE INDEX IF NOT EXISTS finding_new_idx ON finding (first_seen DESC) WHERE resolved_at IS NULL AND NOT baseline;
