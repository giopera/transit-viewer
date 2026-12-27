# Trasporti (transit-viewer)

Checks the public transport relations of **OpenStreetMap** in Italy, by themselves and against the
timetables that the operators publish. Sister project of
[CSCS](https://github.com/giopera/pun-viewer), [FSCS](https://github.com/giopera/fuel-viewer) and the
other map sites.

- **Web panel:** `web/` (static, GitHub Pages; at <https://transit.giope.re>)
- **API and worker:** `backend/` (Go, Docker Compose; at <https://api-transit.giope.re>)

```
 osm-updater stack: OSM Italy + minutely diffs ──► PostGIS ──► routes, stops, members of the relations
                                                                      │
 this stack:                                             checks on OSM alone ──┐
   BusOne, CCISS (GTFS, NeTEx) ──► a few feeds every night ──► comparison ◄────┴──► API ──► web, Atom feed
                                         trust flags ─────────────┘
```

It only reads OSM: nothing here edits it.

## Timetables

| Source | What | Feeds |
| --- | --- | --- |
| [BusOne proxy](https://proxy.busone.app/) | GTFS put together from open data, also converted from NeTEx | 41 |
| [CCISS, National Access Point](https://www.cciss.it/nap/mmtis/public/it) | GTFS and NeTEx given by the operators to the Ministry | 122 |

Every night at 3:00 (Italian time) the worker checks the 12 feeds that were checked least recently, so each
one has its turn about every two weeks. It asks first whether a feed changed (ETag for BusOne, the date in the
catalogue for CCISS) and downloads it only then. The first start loads all of them, one every 20 seconds.
A feed that suddenly loses most of its lines is believed only the second time.

**The licences of the timetables do not allow copying them into OSM.** The page says where they differ and
never offers a value to paste: check it on site or on a source that OSM accepts.

### Trust flags

Feeds are not all right about the same things, so each has a set of flags in
[`backend/internal/feeds/feeds.json`](backend/internal/feeds/feeds.json), with a note that says why. A
difference is reported only on what is `true`; the rest is at most a hint to find the line.

| Flag | True when |
| --- | --- |
| `positions` | stops are where the feed says, within some metres |
| `stop_names` | the names are those on the pole |
| `stop_codes` | `stop_code` is the number on the pole (`ref=*`) |
| `sequences` | trips serve all the stops listed, in that order |
| `line_refs` | the line number is the one passengers see |
| `line_names` | the line name describes its route |
| `colours` | colours are the operator's, not a default or invented |
| `operators` | the agency is the company that runs the line |
| `headsigns` | destinations are the ones on the vehicle |
| `shapes` | the path comes from the operator and was not computed on OSM (that would compare OSM with itself) |
| `ids` | identifiers are the operator's and stable (`gtfs:*` tags) |
| `complete` | every line is there, so one that is missing is no longer run |

`defaults` has the flags of each source and every feed changes only what it needs. Small regular expressions
(`ref_pattern`, `name_pattern`, ...) clean values such as `BIV U03`. To change a flag without a new version,
point `FEEDS_FILE` to a file with the same format:

```json
{"feeds": [{"id": "cotral", "trust": {"stop_names": false}}]}
```

After each comparison the program also measures how much each feed agrees with OSM. When a flag is `true` but
more than half of at least 30 values disagree, it is switched off for that run. `transit audit` prints the
table, and so does `/v1/feeds`.

## Checks

Each relation gets a level (`error`, `warning`, `info`, `ok`) from its worst problem.

**On OSM alone**

- Path: `gap`, `unsorted`, `unsplit`, `spur`, `no_ways`, `outside`, `oneway`, `access`, `wrong_way`, `closed_way`, `path_reversed`
- Stops: `no_stops`, `stop_far`, `stop_order`, `not_a_stop`, `closed_stop`, `stop_no_name`, `bad_role`
- Tags and scheme: `empty`, `old_scheme`, `direction_roles`, `no_ref`, `no_operator`, `no_from_to`, `from_to`, `from_to_swapped`, `bad_colour`, `fixme`
- `route_master`: `no_master`, `many_masters`, `master_ref`, `master_mode`

**Against the timetable**

- `stops_missing`, `stops_extra`, `stop_moved`, `stop_names`, `stop_codes`
- `ref_differs`, `ref_variant`, `colour_differs`, `operator_differs`, `to_differs`, `path_differs`, `variants_missing`
- `gtfs_stale` (the `gtfs:route_id` tag is no longer in the feed), `not_in_feed`

A relation is matched with the sequence of stops of a feed that agrees best: the position of the stops counts
first, then the number of the line and the operator. The outcomes are:

| `match` | Meaning |
| --- | --- |
| `same` | The line is in the timetable, with the same stops, number and path. |
| `differs` | The line is there, but stops, number or path differ. |
| `osm_only` | The operator's feed is complete and does not have it: perhaps no longer run. |
| `feed_only` | A line of the timetable without a relation on OSM. |
| `no_data` | No timetable to compare it with. Only the checks on OSM apply. |

On 26 December 2026: 11,694 relations, 7,757 of them matched (3,241 `same`, 4,516 `differs`), 404 `osm_only`,
3,533 `no_data`, and 6,460 lines of the timetables not found on OSM.

### Scheme and route_master

The legend filters by scheme: `v2` with `public_transport:version=2`, `v1` with version 1 or with
`forward`/`backward` roles, `unset` for the rest. The "Route Master" button opens a view with all the relations
of the `route_master` on the map, each in its colour.

## Simple corrections

"Correggi" opens a view that prepares an `.osc` file with what can be corrected without a choice
(`web/fix.js`, in the browser, with current OSM data only):

- ways out of order, when they form one path without branches; paths listed backwards; roads travelled back and
  forth but listed once;
- stops out of order along the path (only those move), missing or wrong roles;
- `colour` without `#`, `from` and `to` swapped, or missing when the first and last stop have a name.

A correction is kept only if the result has fewer problems. The rest is left to the mapper. Relations with both
directions in one are for the converter.

## Converter from PTv1 to PTv2

A PTv1 relation (version 1 in the tag, or `forward`/`backward` roles) that is complete and has no errors or warnings gets a
"Converti In PTv2" button, which opens a view with only that relation on the map. `web/convert.js` runs in the browser: it downloads the current relation from the OSM API,
uses only OSM data, and prepares an `.osc` file to review and upload with JOSM. The site never edits OSM.

- One relation for each direction, with ordered ways and no `forward`/`backward` roles, plus the
  `route_master` (the existing one, if there is one). The original relation keeps its id and history as the
  first direction.
- Without `forward`/`backward` roles the relation often is one direction already: it is kept as one, unless its
  stops are on both sides of the road. A button switches between one and two directions.
- Stops go to the direction that passes with the stop on its right.
- Where a direction cannot use the road of the other one (split roundabouts, one-way streets) for up to
  600 m, the script looks for the legal way on the roads around it. The page lists what it moved.
- Where the stretch is longer, or no legal way is found, the file has a gap and the page says where the right
  path must be added by hand. It also warns about ways left out, ways to split and stops far from the path.
- If the termini found are wrong, two menus let you pick them and redo the path.

## API

Read-only JSON with ETag caching and gzip. `GET /docs` has the OpenAPI page.

| Endpoint | Description |
| --- | --- |
| `GET /v1/routes?bbox=minLon,minLat,maxLon,maxLat` | Relations and missing lines as GeoJSON points (counts per cell when more than `limit`). |
| `GET /v1/lines?bbox=...` | The same, with their paths. |
| `GET /v1/routes/{id}` | Everything about one: `r<relation id>` or `f:<feed>:<line>`. |
| `GET /v1/masters/{id}` | A `route_master` with its relations and their paths. |
| `GET /v1/list` | A list to go through, the worst first. |
| `GET /v1/changes.atom` | Atom feed of the new problems, for example only of one operator. |
| `GET /v1/feeds` | Feeds, trust flags, last check, agreement with OSM. |
| `GET /v1/stats`, `GET /v1/status` | Totals, state of the data. |

Filters: `match`, `health`, `modes`, `scheme` (`v1`, `v2`, `unset`), `issue`, `feed`, `operator`, `ref`, `bbox`.

## Running it (Docker)

It needs a running [osm-updater](https://github.com/giopera/osm-updater) stack, **0.5.0 or later** (it tracks
the members of the relations), on the same host. It uses its own schema (`transit`), feed (`transit_routes`)
and port (8090). The comparison takes about half a minute and 1.2 GB of memory, at most once an hour.

```sh
# 1. In the osm-updater directory: update it, then make a database login
docker compose pull && docker compose up -d
docker compose exec updater osm-updater add-client transit

# 2. Here
git clone https://github.com/giopera/transit-viewer.git && cd transit-viewer
cp .env.example .env        # set TRANSIT_DATABASE_URL (step 1), UPDATER_TOKEN (the updater's CONTROL_TOKEN) and BUSONE_CLIENT
docker compose up -d
docker compose logs -f worker
```

Then point `api-transit.giope.re` at `127.0.0.1:8090`. The new feed makes the updater read its Italy extract
again: the other sites get no OSM changes until that ends (some minutes). Loading all the timetables takes
one to two hours the first time; the site works in the meantime with what is there.

To update: `git pull && docker compose pull && docker compose up -d`.

```sh
docker compose exec worker transit refresh cotral   # check a feed now
docker compose exec worker transit build            # run the comparison now
docker compose exec worker transit audit            # how the feeds agree with OSM
docker compose exec worker transit check 7382079    # what is wrong with a relation
```

## Web panel

A static page in Italian (MapLibre GL, no build step). Test it with
`python -m http.server -d web 5173` and `http://localhost:5173/?api=http://localhost:8090`.

`web/ui.css` and `web/ui.js` are the same files in all the map sites; `data-site` on `<body>` selects
the site. After a change, copy both files to the other repositories.

## Development

```sh
cd backend
go vet ./... && go test ./...
go build -o transit ./cmd/transit
./transit read cotral gtfs.zip          # what the reader understands of a feed
```

When the readers or the comparison change what they produce, raise `readerVersion` (`internal/feeds`) or
`ModelVersion` (`internal/pipeline`): the worker then does its work again without being asked.

## Licences and attribution

- Code: MIT (see `LICENSE`).
- Timetables: of each operator, through [BusOne](https://proxy.busone.app/) and the
  [National Access Point](https://www.cciss.it/nap/mmtis/public/it); each feed keeps its licence.
- OpenStreetMap data © OpenStreetMap contributors, [ODbL](https://www.openstreetmap.org/copyright). The comparison output contains OSM data.
- Basemap: MapTiler with a key, otherwise the OSM vector tiles and the CC0 "colorful" style in `web/basemap/`.
