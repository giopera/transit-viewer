/* Trasporti: le relazioni del trasporto pubblico di OpenStreetMap, controllate e confrontate
   con gli orari degli operatori. Plain JS + MapLibre, nessun passaggio di build. */
(function () {
  "use strict";

  const { esc, HOVER, flash } = UI; // interfaccia comune (ui.js)

  const cfg = window.TRANSIT_VIEWER_CONFIG;
  const params = new URLSearchParams(location.search);
  const placed = /\d/.test(location.hash); // il collegamento dice già dove guardare
  const API = (params.get("api") || cfg.apiUrl).replace(/\/$/, "");

  // Ogni relazione ha tre categorie indipendenti:
  //  - mezzo;
  //  - confronto con l'orario dell'operatore (colore del punto e della linea);
  //  - controllo della sola relazione OSM (anello attorno al punto).
  // [chiave, colore, etichetta, descrizione]
  const MATCH = [
    ["same", "#16a34a", "Corrisponde", "La linea è nell'orario dell'operatore, senza differenze importanti"],
    ["differs", "#ea580c", "Diversa", "La linea è nell'orario, ma le fermate, il numero o il percorso non coincidono"],
    ["osm_only", "#7c3aed", "Solo OSM", "L'operatore pubblica tutte le sue linee e questa non c'è: forse è stata soppressa"],
    ["feed_only", "#2563eb", "Solo Orario", "Linea dell'orario che non ha una relazione su OSM. Il tratto unisce le fermate"],
    ["no_data", "#94a3b8", "Senza Confronto", "Nessun orario disponibile per questa linea: valgono solo i controlli su OSM"],
  ];
  const HEALTH = [
    ["ok", "#4ade80", "Nessun Problema", "Percorso continuo, fermate e tag a posto"],
    ["info", "#38bdf8", "Da Migliorare", "Dettagli: tag facoltativi mancanti, ruoli, vecchio schema"],
    ["warning", "#f59e0b", "Da Controllare", "Qualcosa non torna: senso unico, fermate in disordine, differenze con l'orario"],
    ["error", "#e11d48", "Rotta", "Percorso interrotto o relazione vuota"],
    ["none", "#cbd5e1", "Non Su OSM", "Linea che esiste solo nell'orario"],
  ];
  // Mezzi: più valori di route=* sotto la stessa voce.
  const MODES = [
    ["bus", ["bus", "trolleybus", "share_taxi"], "Autobus", "Autobus, filobus e taxi collettivi"],
    ["tram", ["tram"], "Tram", "Tranvie urbane ed extraurbane"],
    ["metro", ["subway", "light_rail", "monorail"], "Metropolitana", "Metropolitane, metro leggere e monorotaie"],
    ["train", ["train"], "Treno", "Servizi ferroviari"],
    ["ferry", ["ferry"], "Traghetto", "Traghetti, vaporetti e battelli"],
    ["funicular", ["funicular"], "Funicolare", "Funicolari e ascensori inclinati"],
  ];
  // Schema del trasporto pubblico: vale solo per le relazioni, non per le linee del solo orario.
  const SCHEMES = [
    ["v2", "2", "PTv2", "Una relazione per direzione, con public_transport:version=2"],
    ["v1", "1", "PTv1", "Schema vecchio: lo dice il tag, oppure le strade hanno i ruoli forward e backward"],
    ["unset", "?", "Non Indicato", "Manca public_transport:version e i ruoli non dicono quale schema è"],
  ];
  const MODE_OF = Object.fromEntries(MODES.flatMap(([k, list]) => list.map((m) => [m, k])));
  const SCHEME_NAME = { v1: "PTv1", v2: "PTv2" };
  const MODE_NAME = { bus: "Autobus", trolleybus: "Filobus", share_taxi: "Taxi Collettivo", tram: "Tram", subway: "Metropolitana", light_rail: "Metro Leggera",
    monorail: "Monorotaia", train: "Treno", ferry: "Traghetto", funicular: "Funicolare" };

  // Problemi: [titolo, spiegazione]. I valori tra parentesi quadre vengono dall'API.
  const ISSUES = {
    empty: ["Relazione vuota", () => "Non ha membri."],
    gap: ["Percorso interrotto", (i) => `${plural(i.n, "interruzione", "interruzioni")}, la più lunga di ${metres(i.other)}.`],
    unsorted: ["Way non in ordine", (i) => `Le strade si toccano, ma nell'elenco sono in disordine in ${plural(i.n, "punto", "punti")}.`],
    unsplit: ["Way da dividere", (i) => `Il percorso lascia ${plural(i.n, "way", "way")} a metà: va divisa nel punto in cui gira.`],
    spur: ["Tratto percorso due volte", (i) => `Il mezzo torna indietro su ${plural(i.n, "way che la relazione elenca", "way che la relazione elenca")} una volta sola.`],
    no_ways: ["Nessuna strada", () => "Ci sono le fermate ma non il percorso."],
    no_stops: ["Nessuna fermata", () => "C'è il percorso ma non le fermate."],
    stop_far: ["Fermate lontane dal percorso", (i) => `${plural(i.n, "fermata è", "fermate sono")} troppo lontane dalle strade della relazione.`],
    stop_order: ["Fermate in disordine", (i) => `${plural(i.n, "fermata non segue", "fermate non seguono")} l'ordine del percorso.`],
    path_reversed: ["Percorso al contrario", () => "Le strade sono elencate dall'arrivo alla partenza, le fermate dalla partenza all'arrivo."],
    oneway: ["Senso unico al contrario", (i) => `${plural(i.n, "way percorsa", "way percorse")} contromano, senza corsie o deroghe per i bus.`],
    access: ["Strada vietata", (i) => `${plural(i.n, "way ha", "way hanno")} un divieto di accesso senza eccezione per i bus.`],
    wrong_way: ["Way non adatta", (i) => `${plural(i.n, "way non è", "way non sono")} una strada o un binario per questo mezzo.`],
    closed_way: ["Way in costruzione o dismessa", (i) => `${plural(i.n, "way non è percorribile", "way non sono percorribili")}.`],
    not_a_stop: ["Membro che non è una fermata", (i) => `${plural(i.n, "membro ha", "membri hanno")} il ruolo di fermata ma nessun tag da fermata.`],
    closed_stop: ["Fermata dismessa", (i) => `${plural(i.n, "fermata è segnata", "fermate sono segnate")} come non più in uso.`],
    bad_role: ["Ruoli da correggere", (i) => `${plural(i.n, "membro ha", "membri hanno")} un ruolo mancante o non previsto.`],
    outside: ["Esce dai confini", (i) => `${plural(i.n, "membro è", "membri sono")} fuori dall'area italiana: percorso e fermate non si possono controllare del tutto.`],
    old_scheme: ["Vecchio schema", () => "Andata e ritorno sono nella stessa relazione (schema 1): conviene una relazione per direzione."],
    direction_roles: ["Ruoli di direzione superflui", () => "Nello schema 2 le way non hanno i ruoli forward e backward."],
    stop_no_name: ["Fermate senza nome", (i) => plural(i.n, "fermata", "fermate") + "."],
    no_ref: ["Manca il numero", () => "La relazione non ha il tag ref."],
    no_operator: ["Manca l'operatore", () => "Non ci sono né operator né network."],
    no_from_to: ["Mancano partenza e arrivo", () => "Non ci sono i tag from e to."],
    from_to: ["Partenza e arrivo diversi dalle fermate", both("Tag", "fermate")],
    from_to_swapped: ["Partenza e arrivo scambiati", both("Tag", "fermate")],
    bad_colour: ["Colore non valido", (i) => `colour=${i.osm}: serve un nome o un codice come #1a2b3c.`],
    fixme: ["Nota dei mappatori", (i) => i.osm],
    no_master: ["Senza route_master", () => "Le direzioni della linea non sono raccolte in una route_master."],
    many_masters: ["Più route_master", () => "La relazione è membro di più di una route_master."],
    master_ref: ["Numero diverso dalla route_master", both("Relazione", "route_master")],
    master_mode: ["Mezzo diverso dalla route_master", both("Relazione", "route_master")],
    stops_missing: ["Fermate mancanti", (i) => `${plural(i.n, "fermata dell'orario non è", "fermate dell'orario non sono")} nella relazione.`],
    stops_extra: ["Fermate in più", (i) => `${plural(i.n, "fermata della relazione non è", "fermate della relazione non sono")} nell'orario.`],
    stop_moved: ["Fermate spostate", (i) => `${plural(i.n, "fermata con lo stesso nome è", "fermate con lo stesso nome sono")} a più di 100 metri dalla posizione dell'orario.`],
    stop_names: ["Nomi delle fermate", (i) => `${plural(i.n, "fermata ha", "fermate hanno")} un nome del tutto diverso.`],
    stop_codes: ["Numeri delle fermate", (i) => `${plural(i.n, "palina ha", "paline hanno")} un numero diverso.`],
    ref_differs: ["Numero della linea diverso", both("OSM", "orario")],
    ref_variant: ["Variante della linea", both("OSM", "orario")],
    colour_differs: ["Colore diverso", both("OSM", "orario")],
    operator_differs: ["Operatore diverso", both("OSM", "orario")],
    to_differs: ["Destinazione diversa", both("OSM", "orario")],
    gtfs_stale: ["Codice GTFS non più valido", (i) => `gtfs:route_id=${i.osm} non è nell'orario attuale.`],
    path_differs: ["Percorso diverso", (i) => `Il ${i.n}% del percorso dell'operatore è lontano più di 60 metri dalla relazione.`],
    variants_missing: ["Varianti senza relazione", (i) => `${plural(i.n, "altro percorso frequente", "altri percorsi frequenti")} di questa linea non sono su OSM.`],
    not_in_feed: ["Assente dall'orario", () => "L'operatore pubblica tutte le linee e questa non c'è più."],
  };
  function both(a, b) { return (i) => `${a}: ${i.osm || "niente"}; ${b}: ${i.other || "niente"}.`; }

  const FLAGS = [["positions", "Posizioni"], ["sequences", "Fermate Servite"], ["stop_names", "Nomi Fermate"], ["stop_codes", "Numeri Fermate"], ["line_refs", "Numeri Linee"],
    ["line_names", "Nomi Linee"], ["operators", "Operatori"], ["headsigns", "Destinazioni"], ["colours", "Colori"], ["shapes", "Percorsi"], ["ids", "Codici GTFS"], ["complete", "Elenco Completo"]];

  const COLOR = Object.fromEntries([...MATCH, ...HEALTH].map(([t, c]) => [t, c]));
  const NAME = Object.fromEntries([...MATCH, ...HEALTH].map(([t, , n]) => [t, n]));
  const DESC = Object.fromEntries(MATCH.map(([t, , , d]) => [t, d]));
  const NUM = new Intl.NumberFormat("it-IT");
  const PCT = new Intl.NumberFormat("it-IT", { style: "percent", maximumFractionDigits: 1 });
  const DATE_FMT = new Intl.DateTimeFormat("it-IT", { dateStyle: "medium", timeStyle: "short", timeZone: "Europe/Rome" });
  const DAY_FMT = new Intl.DateTimeFormat("it-IT", { day: "numeric", month: "long", year: "numeric", timeZone: "Europe/Rome" });
  function plural(n, one, many) { return `${NUM.format(n)} ${n === 1 ? one : many}`; }
  function metres(m) { m = Number(m) || 0; return m >= 1000 ? `${NUM.format(Math.round(m / 100) / 10)} km` : `${NUM.format(m)} m`; }

  // Filtri: "k:<mezzo>", "m:<confronto>", "h:<controllo>", "s:<schema>". Una relazione è visibile se
  // tutte le sue categorie sono attive.
  const ALL_KEYS = [...MODES.map(([t]) => "k:" + t), ...MATCH.map(([t]) => "m:" + t), ...HEALTH.map(([t]) => "h:" + t), ...SCHEMES.map(([t]) => "s:" + t)];
  const saved = JSON.parse(localStorage.getItem("tv-filters") || "null");
  const enabled = new Set((saved || ALL_KEYS).filter((k) => ALL_KEYS.includes(k)));
  // Scelte salvate prima che ci fosse lo schema: tutti visibili.
  if (!localStorage.getItem("tv-schemes")) { SCHEMES.forEach(([t]) => enabled.add("s:" + t)); localStorage.setItem("tv-schemes", "1"); }
  // Le linee senza relazione non hanno uno schema: spariscono quando se ne sceglie uno.
  const passes = (m, h, mode, scheme) => (scheme ? enabled.has("s:" + scheme) : m !== "feed_only" || SCHEMES.every(([t]) => enabled.has("s:" + t))) && enabled.has("m:" + m) && enabled.has("h:" + h) && enabled.has("k:" + (MODE_OF[mode] || "bus"));

  // ---------------------------------------------------------------- legenda
  const legendEl = document.getElementById("legend-items");
  const legendItems = {};
  const openGroups = JSON.parse(localStorage.getItem("tv-groups") || '["m:"]'); // gli altri si aprono con un clic
  function legendGroup(title, prefix, items, swatch) {
    const group = document.createElement("details");
    group.className = "lg-group";
    group.open = openGroups.includes(prefix);
    group.innerHTML = `<summary>${title}<span class="flag" hidden></span></summary>`;
    group.addEventListener("toggle", () => {
      const list = [...legendEl.children].filter((g) => g.open).map((g) => g.dataset.prefix);
      localStorage.setItem("tv-groups", JSON.stringify(list));
    });
    group.dataset.prefix = prefix;
    legendEl.appendChild(group);
    for (const [t, color, name, desc] of items) {
      const key = prefix + t;
      const btn = document.createElement("button");
      btn.className = "lg-item";
      btn.type = "button";
      btn.setAttribute("aria-pressed", String(enabled.has(key)));
      btn.innerHTML = `${swatch(color)}<span class="name">${name}</span><span class="lg-n"></span><span class="tip">${desc}</span>`;
      btn.addEventListener("click", () => {
        if (enabled.has(key)) enabled.delete(key); else enabled.add(key);
        btn.setAttribute("aria-pressed", String(enabled.has(key)));
        localStorage.setItem("tv-filters", JSON.stringify([...enabled]));
        updateFiltered();
        render(); // i filtri lavorano sui dati già scaricati: nessuna nuova richiesta
      });
      legendItems[key] = btn;
      group.appendChild(btn);
    }
  }
  const issueEl = document.getElementById("issue");
  function showAll() {
    ALL_KEYS.forEach((k) => enabled.add(k));
    Object.values(legendItems).forEach((b) => b.setAttribute("aria-pressed", "true"));
    localStorage.removeItem("tv-filters");
    if (issueEl.value) { issueEl.value = ""; reload(); }
    updateFiltered();
    render();
  }
  function updateFiltered() {
    UI.setFiltered(!!issueEl.value || !ALL_KEYS.every((k) => enabled.has(k)), showAll);
    for (const g of legendEl.children) // un punto sui gruppi con qualcosa di nascosto, anche da chiusi
      g.querySelector(".flag").hidden = ALL_KEYS.every((k) => !k.startsWith(g.dataset.prefix) || enabled.has(k));
  }
  legendGroup("Confronto Con L'Orario", "m:", MATCH, (c) => `<span class="swatch" style="background:${c}"></span>`);
  legendGroup("Controllo Su OSM", "h:", HEALTH, (c) => `<span class="swatch ring" style="border-color:${c}"></span>`);
  legendGroup("Schema Su OSM", "s:", SCHEMES, (c) => `<span class="swatch scheme">${c}</span>`);
  legendGroup("Mezzo", "k:", MODES, () => '<span class="swatch kind"></span>');
  updateFiltered();

  document.getElementById("atom").href = `${API}/v1/changes.atom`;
  document.getElementById("docs").href = `${API}/docs`;

  // ---------------------------------------------------------------- mappa
  const map = UI.createMap(cfg);
  const empty = { type: "FeatureCollection", features: [] };
  const fc = (features) => ({ type: "FeatureCollection", features });
  const by = (prop, list) => ["match", ["get", prop], ...list.flatMap(([t, c]) => [t, c]), "#94a3b8"];
  const STOP_COLOR = [["ok", "#16a34a"], ["missing", "#dc2626"], ["extra", "#ea580c"], ["none", "#64748b"]];
  const LINES_FROM = 11; // zoom da cui si vedono i percorsi

  map.on("load", () => {
    for (const id of ["lines", "routes", "sel-line", "sel-stops", "sel-issues"]) map.addSource(id, { type: "geojson", data: empty });
    const width = (a, b, c) => ["interpolate", ["linear"], ["zoom"], 11, a, 14, b, 18, c];
    map.addLayer({ id: "lines", type: "line", source: "lines", filter: ["!=", ["get", "match"], "feed_only"], layout: { "line-join": "round", "line-cap": "round" },
      paint: { "line-color": by("match", MATCH), "line-width": width(1.4, 2.6, 5), "line-opacity": 0.75 } });
    map.addLayer({ id: "lines-feed", type: "line", source: "lines", filter: ["==", ["get", "match"], "feed_only"],
      paint: { "line-color": COLOR.feed_only, "line-width": width(1, 1.8, 3), "line-opacity": 0.6, "line-dasharray": [2, 2] } });
    map.addLayer({ id: "routes", type: "circle", source: "routes",
      paint: { "circle-radius": ["interpolate", ["linear"], ["zoom"], 8, 5, 13, 7, 17, 9], "circle-color": by("match", MATCH),
        "circle-stroke-width": ["match", ["get", "health"], ["error", "warning"], 3, 1.5],
        "circle-stroke-color": ["match", ["get", "health"], "error", COLOR.error, "warning", COLOR.warning, "#fff"] } });
    // Relazione scelta: percorso, fermate e punti con un problema.
    map.addLayer({ id: "sel-casing", type: "line", source: "sel-line", layout: { "line-join": "round", "line-cap": "round" },
      paint: { "line-color": "#fff", "line-width": width(8, 10, 14), "line-opacity": 0.9, "line-offset": ["coalesce", ["get", "offset"], 0] } });
    map.addLayer({ id: "sel-line", type: "line", source: "sel-line", layout: { "line-join": "round", "line-cap": "round" },
      paint: { "line-color": ["get", "color"], "line-width": width(4, 5.5, 8), "line-offset": ["coalesce", ["get", "offset"], 0] } });
    map.addLayer({ id: "sel-issues", type: "circle", source: "sel-issues",
      paint: { "circle-radius": 11, "circle-color": "rgba(225,29,72,0.15)", "circle-stroke-width": 2.5, "circle-stroke-color": COLOR.error } });
    map.addLayer({ id: "sel-stops", type: "circle", source: "sel-stops",
      paint: { "circle-radius": ["interpolate", ["linear"], ["zoom"], 9, 2.5, 13, 5, 17, 8],
        "circle-color": ["match", ["get", "s"], "missing", "#fff", by("s", STOP_COLOR)],
        "circle-stroke-width": ["interpolate", ["linear"], ["zoom"], 9, 1, 13, 2], "circle-stroke-color": ["match", ["get", "s"], "missing", by("s", STOP_COLOR), "#fff"] } });

    const clickable = ["routes", "lines", "lines-feed", "sel-stops"];
    for (const layer of clickable) {
      map.on("mouseenter", layer, () => (map.getCanvas().style.cursor = "pointer"));
      map.on("mouseleave", layer, () => (map.getCanvas().style.cursor = ""));
    }
    map.on("click", (e) => {
      const { x, y } = e.point, box = [[x - 5, y - 5], [x + 5, y + 5]];
      const stop = map.queryRenderedFeatures(box, { layers: ["sel-stops"] })[0];
      if (stop && shown) { // una fermata della relazione aperta: resta aperta
        const s = JSON.parse(stop.properties.row);
        if (!focused) openRoute(shown.id, e.lngLat, shown);
        new maplibregl.Popup({ offset: 10 }).setLngLat(stop.geometry.coordinates).setHTML(stopHTML(s)).addTo(map);
        return;
      }
      const point = map.queryRenderedFeatures(e.point, { layers: ["routes"] })[0];
      if (point) return openRoute(point.properties.id, UI.pointOf(point));
      const found = new Map();
      for (const f of map.queryRenderedFeatures(box, { layers: ["lines", "lines-feed"] })) found.set(f.properties.id, f.properties);
      if (found.size === 1) openRoute([...found.keys()][0], e.lngLat);
      else if (found.size) choose([...found.values()], e.lngLat);
    });
    map.on("moveend", update);
    update();
    const wanted = params.get("r");
    if (/^\d+$/.test(wanted || "")) openRoute("r" + wanted, null);
    else if (/^f:/.test(wanted || "")) openRoute(wanted, null);
  });

  // ---------------------------------------------------------------- dati per tile
  // Punti: la vista è divisa in tile (web mercator), scaricate una volta sola. Da lontano
  // l'API conta le relazioni per celle; una tile con tutti i punti vale anche più da vicino.
  const MIN_TZ = 3, MAX_TZ = 13, POINTS_FROM_TZ = 10, TILE_LIMIT = 1500, GRID = 4, CACHE_MAX = 600;
  const cache = new Map(), pending = new Set();
  let generation = null, epoch = 0;

  const lon2x = (lon, z) => Math.floor(((lon + 180) / 360) * 2 ** z);
  const lat2y = (lat, z) => {
    const r = (Math.max(-85, Math.min(85, lat)) * Math.PI) / 180;
    return Math.floor(((1 - Math.log(Math.tan(r) + 1 / Math.cos(r)) / Math.PI) / 2) * 2 ** z);
  };
  const x2lon = (x, z) => (x / 2 ** z) * 360 - 180;
  const y2lat = (y, z) => (Math.atan(Math.sinh(Math.PI * (1 - (2 * y) / 2 ** z))) * 180) / Math.PI;
  const tileBbox = (z, x, y) => [x2lon(x, z), y2lat(y + 1, z), x2lon(x + 1, z), y2lat(y, z)];

  function visibleTiles() {
    const z = Math.max(MIN_TZ, Math.min(MAX_TZ, Math.floor(map.getZoom())));
    const b = map.getBounds(), tiles = [];
    const x1 = lon2x(Math.min(179.999, b.getEast()), z), y1 = lat2y(b.getSouth(), z);
    for (let x = lon2x(Math.max(-180, b.getWest()), z); x <= x1; x++) for (let y = lat2y(b.getNorth(), z); y <= y1; y++) tiles.push([z, x, y]);
    return tiles;
  }
  function cached(z, x, y) {
    const own = cache.get(`${z}/${x}/${y}`);
    if (own) return own;
    for (let dz = 1; z - dz >= MIN_TZ; dz++) {
      const anc = cache.get(`${z - dz}/${x >> dz}/${y >> dz}`);
      if (anc && !anc.clustered) return anc;
    }
    return null;
  }
  const withIssue = (q) => { if (issueEl.value) q.issue = issueEl.value; return new URLSearchParams(q); };

  async function fetchTile(z, x, y) {
    const key = `${z}/${x}/${y}`, mine = epoch;
    if (pending.has(key)) return;
    pending.add(key);
    try {
      const data = await UI.getJSON(`${API}/v1/routes?${withIssue({ bbox: tileBbox(z, x, y).map((v) => v.toFixed(6)).join(","),
        limit: String(z >= POINTS_FROM_TZ ? TILE_LIMIT : 1), grid: String(GRID) })}`);
      if (mine !== epoch) return; // filtro cambiato nel frattempo
      if (generation !== null && data.generation !== generation) cache.clear(); // nuovi dati sul server
      generation = data.generation;
      cache.set(key, { clustered: !!data.clustered, features: data.features });
      while (cache.size > CACHE_MAX) cache.delete(cache.keys().next().value);
      UI.notice("");
    } catch (err) {
      console.error(key, err);
      UI.notice(UI.errorText(err), "Riprova", update);
    } finally {
      pending.delete(key);
    }
  }

  let loads = 0, lineTiles = null;
  const newLineTiles = () => UI.tileLoader({ zoom: 11, onChange: render,
    load: async (bbox) => {
      const data = await UI.getJSON(`${API}/v1/lines?${withIssue({ bbox })}`);
      for (const f of data.features) f.id = `${f.properties.id}@${bbox}`; // ogni tile ha il suo pezzo
      return data;
    } });
  function reload() {
    epoch++;
    cache.clear();
    pending.clear();
    lineTiles = newLineTiles();
    update();
  }
  issueEl.addEventListener("change", () => { updateFiltered(); reload(); });

  async function update() {
    lineTiles ??= newLineTiles();
    if (map.getZoom() >= LINES_FROM) lineTiles.update();
    const queue = visibleTiles().filter(([z, x, y]) => !cached(z, x, y));
    render();
    if (!queue.length) return;
    const loading = document.getElementById("loading");
    loading.hidden = false;
    loads++;
    await Promise.all(Array.from({ length: Math.min(6, queue.length) }, async () => {
      while (queue.length) {
        await fetchTile(...queue.shift());
        render();
      }
    }));
    if (--loads === 0) loading.hidden = true;
  }

  // ---------------------------------------------------------------- disegno
  const markers = new Map(); // chiave aggregato -> marker HTML
  let hoverPopup = null;

  function render() {
    if (!map.getSource("routes")) return;
    const withLines = map.getZoom() >= LINES_FROM;
    const seen = new Set(), used = new Set(), points = [], clusters = [];
    for (const [z, x, y] of visibleTiles()) {
      const t = cached(z, x, y);
      if (!t || used.has(t)) continue;
      used.add(t);
      if (t.clustered) { clusters.push(...t.features); continue; }
      for (const f of t.features) {
        const p = f.properties;
        // Da vicino chi ha un percorso si vede come linea: il punto sarebbe un doppione.
        if (seen.has(p.id) || (withLines && p.line) || !passes(p.match, p.health, p.mode, p.scheme)) continue;
        seen.add(p.id);
        points.push(UI.withPoint(f));
      }
    }
    map.getSource("routes").setData(fc(points));
    map.getSource("lines").setData(withLines && lineTiles ? fc(lineTiles.features().filter((f) => passes(f.properties.match, f.properties.health, f.properties.mode, f.properties.scheme))) : empty);
    renderClusters(clusters);
  }

  const MIN_SPACING = 110; // distanza minima in px tra i centri di due aggregati
  const pieRadius = (total) => Math.round(21 + 7 * Math.log10(total + 1));

  // Unisce gli aggregati che sullo schermo si sovrapporrebbero.
  function mergeOnScreen(clusters) {
    const items = [];
    for (const f of clusters) {
      const counts = {}, health = {};
      let total = 0;
      for (const [key, n] of Object.entries(f.properties.counts)) {
        const [m, h, mode, scheme] = key.split("|");
        if (!n || !passes(m, h, mode, scheme)) continue;
        counts[m] = (counts[m] || 0) + n;
        health[h] = (health[h] || 0) + n;
        total += n;
      }
      if (!total) continue;
      const [lon, lat] = f.geometry.coordinates, pt = map.project([lon, lat]);
      items.push({ lon, lat, x: pt.x, y: pt.y, counts, health, total });
    }
    items.sort((a, b) => b.total - a.total);
    const kept = [];
    for (const it of items) {
      const host = kept.find((k) => Math.hypot(k.x - it.x, k.y - it.y) < Math.max(MIN_SPACING, pieRadius(k.total) + pieRadius(it.total) + 12));
      if (!host) { kept.push(it); continue; }
      const w = host.total + it.total;
      for (const k of ["lon", "lat", "x", "y"]) host[k] = (host[k] * host.total + it[k] * it.total) / w;
      for (const k of ["counts", "health"]) for (const [t, n] of Object.entries(it[k])) host[k][t] = (host[k][t] || 0) + n;
      host.total = w;
    }
    return kept;
  }

  function renderClusters(clusters) {
    const keep = new Set();
    for (const c of mergeOnScreen(clusters)) {
      const center = [c.lon, c.lat];
      const sig = `${c.lon.toFixed(5)},${c.lat.toFixed(5)}|${JSON.stringify(c.counts)}|${JSON.stringify(c.health)}`;
      keep.add(sig);
      if (markers.has(sig)) continue;
      const el = pieElement(c);
      el.addEventListener("click", (e) => {
        e.stopPropagation();
        hoverPopup?.remove();
        map.easeTo({ center, zoom: Math.min(map.getZoom() + 2, 16) });
      });
      el.addEventListener("pointerenter", (e) => {
        if (e.pointerType !== "mouse" || !HOVER.matches) return; // al tocco: solo ingrandimento
        hoverPopup?.remove();
        hoverPopup = new maplibregl.Popup({ closeButton: false, offset: el.offsetWidth / 2 + 4, className: "pie-popup" })
          .setLngLat(center).setHTML(pieDetails(c)).addTo(map);
      });
      el.addEventListener("pointerleave", () => { hoverPopup?.remove(); hoverPopup = null; });
      markers.set(sig, new maplibregl.Marker({ element: el }).setLngLat(center).addTo(map));
    }
    for (const [sig, m] of markers) if (!keep.has(sig)) { m.remove(); markers.delete(sig); }
  }

  // Anello esterno: confronto con l'orario; interno: controllo su OSM.
  function ring(r, outer, inner, parts, total) {
    let angle = -Math.PI / 2, out = "";
    const p = (rad, a) => `${(r + rad * Math.cos(a)).toFixed(2)} ${(r + rad * Math.sin(a)).toFixed(2)}`;
    for (const [color, n] of parts) {
      const frac = n / total;
      if (frac <= 0) continue;
      if (frac >= 0.9999) return `<circle cx="${r}" cy="${r}" r="${(outer + inner) / 2}" fill="none" stroke="${color}" stroke-width="${outer - inner}"/>`;
      const a1 = angle + frac * 2 * Math.PI, large = frac > 0.5 ? 1 : 0;
      out += `<path d="M ${p(outer, angle)} A ${outer} ${outer} 0 ${large} 1 ${p(outer, a1)} L ${p(inner, a1)} A ${inner} ${inner} 0 ${large} 0 ${p(inner, angle)} Z" fill="${color}"/>`;
      angle = a1;
    }
    return out;
  }
  const pieHealth = (t) => (t === "none" ? "var(--line)" : COLOR[t]);
  function pieElement({ counts, health, total }) {
    const r = pieRadius(total), r1 = r * 0.74, r2 = r * 0.56, size = r * 2;
    const el = document.createElement("div");
    el.className = "pie";
    el.innerHTML = `<svg width="${size}" height="${size}" viewBox="0 0 ${size} ${size}"><circle cx="${r}" cy="${r}" r="${r}" class="bg"/>
      ${ring(r, r, r1 + 1, MATCH.map(([t, c]) => [c, counts[t] || 0]), total)}${ring(r, r1, r2 + 1, HEALTH.map(([t]) => [pieHealth(t), health[t] || 0]), total)}
      <text x="50%" y="50%" text-anchor="middle" dominant-baseline="central" font-size="${Math.max(10, Math.round(r2 * 0.6))}">${NUM.format(total)}</text></svg>`;
    return el;
  }
  function pieDetails({ counts, health, total }) {
    const row = (sw, name, n) => `<tr><td>${sw}${name}</td><td class="n">${PCT.format(n / total)}</td><td class="n">${NUM.format(n)}</td></tr>`;
    const m = MATCH.filter(([t]) => counts[t]).map(([t, c, n]) => row(`<span class="sw" style="background:${c}"></span>`, n, counts[t])).join("");
    const h = HEALTH.filter(([t]) => health[t]).map(([t, , n]) => row(`<span class="sw ring" style="border-color:${pieHealth(t)}"></span>`, n, health[t])).join("");
    return `<div class="pie-details"><b>${plural(total, "linea", "linee")}</b><table>${m}<tr class="sep"><td colspan="3"></td></tr>${h}</table>
      <div class="hint">Clic per ingrandire</div></div>`;
  }

  // ---------------------------------------------------------------- dettagli
  let shown = null; // relazione aperta
  function select(d) {
    shown = d;
    focusOn(false);
    const f = (geometry, properties) => ({ type: "Feature", geometry, properties });
    map.getSource("sel-line").setData(d?.geometry ? f(d.geometry, { color: COLOR[d.match] }) : empty);
    map.getSource("sel-stops").setData(fc((d?.stops || []).map((s) => f({ type: "Point", coordinates: s.at || s.fat }, { s: s.s, row: JSON.stringify(s) }))));
    map.getSource("sel-issues").setData(empty);
    const dim = d ? 0.18 : null; // le altre linee si fanno da parte
    map.setPaintProperty("lines", "line-opacity", dim ?? 0.75);
    map.setPaintProperty("lines-feed", "line-opacity", dim ?? 0.6);
    const url = new URL(location.href);
    if (d) url.searchParams.set("r", d.osm ? d.osm.id : d.id); else url.searchParams.delete("r");
    history.replaceState(history.state, "", url);
  }
  // Vista a parte, per la conversione e per la route_master: sulla mappa resta solo la
  // relazione aperta, e la scheda va a sinistra al posto del menu.
  let focused = false;
  function focusOn(on) {
    focused = on;
    document.body.classList.toggle("focused", on);
    if (on) hoverPopup?.remove();
    for (const id of ["lines", "lines-feed", "routes"]) map.setLayoutProperty(id, "visibility", on ? "none" : "visible");
  }
  // Lo spazio libero accanto alla scheda: a destra sul computer, in basso sul telefono.
  const room = () => (innerWidth > 720 ? { top: 60, bottom: 60, left: focused ? 480 : 60, right: focused ? 90 : 480 } : { top: 90, bottom: innerHeight * 0.62, left: 40, right: 60 });
  function showPlaces(at) {
    map.getSource("sel-issues").setData(fc(at.map((c) => ({ type: "Feature", properties: {}, geometry: { type: "Point", coordinates: c } }))));
    const b = at.reduce((x, c) => x.extend(c), new maplibregl.LngLatBounds(at[0], at[0]));
    map.fitBounds(b, { maxZoom: 17, duration: 600, padding: room() });
  }

  const title = (d) => `${d.ref ? `<span class="ref" style="--c:${COLOR[d.match]}">${esc(d.ref)}</span>` : ""}${esc(d.name || (d.ref ? MODE_NAME[d.mode] : "Linea senza nome"))}`;

  // Più linee nello stesso punto: si sceglie da un elenco.
  function choose(list, lngLat) {
    const popup = UI.openDetails(lngLat);
    list.sort((a, b) => a.ref.localeCompare(b.ref, "it", { numeric: true }) || a.name.localeCompare(b.name));
    popup.setHTML(`<div class="popup"><h3>${plural(list.length, "linea passa", "linee passano")} di qui</h3>
      <ul class="choices">${list.map((d) => `<li><button type="button" data-id="${esc(d.id)}">${title(d)}</button></li>`).join("")}</ul></div>`);
    document.querySelectorAll("#sheet-body [data-id]").forEach((b) => b.addEventListener("click", () => openRoute(b.dataset.id, lngLat)));
  }

  async function openRoute(id, lngLat, known, move = !placed) {
    const popup = UI.openDetails(lngLat || map.getCenter(), () => select(null));
    let d = known;
    try {
      d ??= await UI.getJSON(`${API}/v1/routes/${encodeURIComponent(id)}`);
    } catch (err) {
      popup.setHTML(`<div class="popup">${err.status === 404 ? "Questa relazione non c'è più, o non è una linea di trasporto pubblico in Italia." : UI.errorText(err)}</div>`);
      return;
    }
    if (!popup.isOpen()) return;
    if (!lngLat) { // aperta da un collegamento
      popup.setPosition(d.point);
      if (move) fit(d);
    }
    popup.setHTML(detailsHTML(d));
    select(d);
    wire(d);
  }
  function fit(d) {
    const pts = d.stops.map((s) => s.at || s.fat);
    if (d.geometry) d.geometry.coordinates.forEach((l) => pts.push(...l));
    fitPoints(pts);
  }
  function fitPoints(pts) {
    if (!pts.length) return;
    const b = pts.reduce((x, c) => x.extend(c), new maplibregl.LngLatBounds(pts[0], pts[0]));
    map.fitBounds(b, { maxZoom: 15, duration: 600, padding: room() });
  }

  const STOP_TEXT = { missing: "Nell'orario, non nella relazione", extra: "Nella relazione, non nell'orario" };
  function stopHTML(s) {
    const osm = s.o && `https://www.openstreetmap.org/${{ n: "node", w: "way", r: "relation" }[s.o[0]]}/${s.o.slice(1)}`;
    return `<div class="popup"><b>${esc(s.n || s.fn || "Fermata senza nome")}</b>${s.r ? ` (${esc(s.r)})` : ""}
      ${STOP_TEXT[s.s] ? `<div class="muted">${STOP_TEXT[s.s]}</div>` : ""}
      ${s.n && s.fn ? `<div class="muted">Orario: ${esc(s.fn)}${s.d ? `, a ${metres(s.d)}` : ""}</div>` : ""}
      ${osm ? `<div class="links"><a href="${osm}" target="_blank" rel="noopener">OpenStreetMap</a></div>` : ""}</div>`;
  }

  function detailsHTML(d) {
    const t = d.tags || {}, count = { ok: 0, missing: 0, extra: 0, none: 0 };
    d.stops.forEach((s) => count[s.s]++);
    const summary = d.match === "feed_only" ? NUM.format(count.missing)
      : count.none ? NUM.format(count.none)
      : [plural(count.ok, "in comune", "in comune"), count.missing && plural(count.missing, "mancante", "mancanti"), count.extra && `${NUM.format(count.extra)} in più`].filter(Boolean).join(", ");
    const row = ([i, n]) => {
      const [name, text] = ISSUES[i.code] || [i.code, () => ""];
      return `<li style="--c:${COLOR[i.level]}"><details><summary><span class="lv" title="${NAME[i.level]}"></span>${name}</summary>
        <div class="tx">${esc(text(i))}${i.code === "old_scheme" && !convertible(d) ? " Il sito può convertirla quando è completa e senza errori o avvisi." : ""}
        ${i.at ? `<button type="button" class="more" data-issue="${n}">Mostra</button>` : ""}</div></details></li>`;
    };
    const all = d.issues.map((i, n) => [i, n]), main = all.filter(([i]) => i.level !== "info"), minor = all.filter(([i]) => i.level === "info");
    const facts = [t.from && t.to && `${t.from} → ${t.to}`, d.operator].filter(Boolean).map(esc).join(" · ");
    const l = d.line, f = d.feed, colour = l?.colour && /^#[0-9A-F]{6}$/i.test(l.colour) ? l.colour : null;
    const partial = f && !f.trust.sequences && d.match === "same" ? '<div class="muted">Per questa fonte le fermate servite non sono affidabili: il confronto si limita a riconoscere la linea.</div>' : "";
    return `<div class="popup">
      <h3>${title(d)}<span class="h-sub">${MODE_NAME[d.mode] || esc(d.mode)}${facts ? ` · ${facts}` : ""}</span></h3>
      <div class="badges"><span class="badge" title="${DESC[d.match]}" style="background:${COLOR[d.match]}">${NAME[d.match]}</span>
        ${d.osm ? `<span class="badge health" style="--c:${COLOR[d.health]}">${NAME[d.health]}</span>` : ""}
        ${SCHEME_NAME[d.scheme] ? `<span class="badge health" style="--c:var(--line)">${SCHEME_NAME[d.scheme]}</span>` : ""}</div>
      ${d.osm ? `<div class="editors">${convertible(d) ? '<button type="button" class="ed primary" data-convert>Converti In PTv2</button>'
        : fixable(d) ? '<button type="button" class="ed primary" data-fix>Correggi</button>' : ""}
        <button type="button" class="ed${convertible(d) || fixable(d) ? "" : " primary"}" id="josm">Apri In JOSM</button></div>
        <div class="links"><a href="${esc(d.osm.url)}" target="_blank" rel="noopener">Relazione ${d.osm.id}</a>${(d.masters || []).map((m) =>
          `<button type="button" data-master="${m}">Route Master${d.masters.length > 1 ? ` ${m}` : ""}</button>`).join("")}</div>` : ""}
      ${main.length ? `<ul class="issues">${main.map(row).join("")}</ul>` : ""}
      ${minor.length ? `<details><summary>Dettagli da migliorare: ${minor.length}</summary><ul class="issues">${minor.map(row).join("")}</ul></details>` : ""}
      ${d.stops.length ? `<details><summary>Fermate: ${summary}</summary><ol class="stops">${d.stops.map((s, i) =>
        `<li class="${s.s}" data-stop="${i}" style="--c:${STOP_COLOR.find(([k]) => k === s.s)[1]}">${esc(s.n || s.fn || "Senza nome")}${s.r ? ` <span class="muted">${esc(s.r)}</span>` : ""}
          ${STOP_TEXT[s.s] && d.match !== "feed_only" ? `<small>${STOP_TEXT[s.s]}</small>` : ""}</li>`).join("")}</ol></details>` : ""}
      ${f ? `<details${d.match === "feed_only" ? " open" : ""}><summary>${d.match === "osm_only" ? "Orario in cui manca" : "Orario"}: ${esc(f.name)}</summary>
        <div>${colour ? `<span class="ref" style="--c:${colour}">${esc(l.ref || " ")}</span>` : l?.ref ? `<b>${esc(l.ref)}</b> ` : ""}${esc(l?.name || "")}</div>
        <div class="muted">${[l?.headsign && `Destinazione ${l.headsign}`, l?.trips > 0 && plural(l.trips, "corsa prevista", "corse previste"), l?.variants > 1 && `${l.variants} percorsi diversi`].filter(Boolean).map(esc).join(" · ")}</div>
        ${flagsHTML(f.trust)}${partial}${f.note ? `<div class="small-note muted">${esc(f.note)}</div>` : ""}
        <div class="small-note muted">Non copiare l'orario in OSM: verifica sul posto o su una fonte ammessa.</div>
        <div class="links"><a href="${esc(f.page)}" target="_blank" rel="noopener">Fonte (${f.source === "nap" ? "CCISS" : "BusOne"})</a></div></details>` : ""}
    </div>`;
  }
  const flagsHTML = (trust) => `<div class="flags">${FLAGS.map(([k, n]) => `<span class="${trust[k] ? "flag-yes" : "flag-no"}" title="${trust[k] ? "Affidabile" : "Non affidabile"}">${n}</span>`).join("")}</div>`;

  // ---------------------------------------------------------------- da PTv1 a PTv2 (convert.js)
  const has = (d, code) => d.issues.some((i) => i.code === code);
  const convertible = (d) => !!d.osm && (d.scheme === "v1" || has(d, "old_scheme")) && ["ok", "info"].includes(d.health) && !has(d, "outside") && !has(d, "fixme");
  // Correzioni semplici (fix.js): si prova se c'è almeno un problema di quel tipo.
  const fixable = (d) => !!d.osm && !has(d, "old_scheme") && d.issues.some((i) => window.FIX.CODES.includes(i.code)
    && (i.code !== "no_from_to" || !["gap", "no_ways", "no_stops", "unsorted"].some((c) => has(d, c))));
  const TRIP_COLOR = ["#2563eb", "#ea580c", "#16a34a", "#c026d3", "#0891b2", "#ca8a04", "#e11d48", "#7c3aed"];

  let opener = ""; // il pulsante che ha aperto la vista a parte
  function openFocus(d, subtitle, button) {
    const sheet = document.getElementById("sheet-body");
    opener = button;
    focusOn(true);
    sheet.innerHTML = `<div class="popup"><button type="button" class="ed" data-back>← Torna Alla Relazione</button>
      <h3>${title(d)}<span class="h-sub">${subtitle}</span></h3><div id="focus"></div></div>`;
    sheet.scrollTop = 0;
    sheet.querySelector("[data-back]").addEventListener("click", closeFocus);
    sheet.querySelector("[data-back]").focus({ preventScroll: true });
    return sheet.querySelector("#focus");
  }
  function closeFocus() {
    const d = shown, sheet = document.getElementById("sheet-body");
    sheet.innerHTML = detailsHTML(d);
    sheet.scrollTop = 0;
    select(d);
    wire(d);
    fit(d); // la scheda torna a destra
    sheet.querySelector(opener)?.focus({ preventScroll: true });
  }
  // Esc torna alla relazione, invece di chiudere tutto (ui.js).
  addEventListener("keydown", (e) => {
    if (e.key !== "Escape" || !focused) return;
    e.stopPropagation();
    closeFocus();
  }, true);

  // ---------------------------------------------------------------- route_master
  async function openMaster(d, id) {
    const box = openFocus(d, `Route Master ${id}`, `[data-master="${id}"]`);
    const osm = `<a class="ed" href="https://www.openstreetmap.org/relation/${id}" target="_blank" rel="noopener">Relazione ${id}</a>`;
    box.innerHTML = '<div class="muted" role="status">Caricamento…</div>';
    let m;
    try {
      m = await UI.getJSON(`${API}/v1/masters/${id}`);
    } catch (err) {
      if (box.isConnected) box.innerHTML = `<div>${err.status === 404 ? "Questa route_master non è nei dati del sito." : esc(UI.errorText(err))}</div><div class="editors">${osm}</div>`;
      return;
    }
    if (!box.isConnected) return; // intanto si può tornare indietro o chiudere
    const t = m.tags, color = (n) => TRIP_COLOR[n % TRIP_COLOR.length];
    box.innerHTML = `<div class="muted">${[t.name, plural(m.routes.length, "relazione", "relazioni")].filter(Boolean).map(esc).join(" · ")}</div>
      <ul class="trips">${m.routes.map((r, n) => (r.known ? `<li style="--c:${color(n)}">
        <button type="button" class="trip" data-only="${n}" aria-pressed="false"${r.geometry ? "" : " disabled"}><b>${r.from && r.to ? `${esc(r.from)} → ${esc(r.to)}` : esc(r.name || `Relazione ${r.relation}`)}</b>
          <small>${[r.length && metres(r.length), NAME[r.health], r.id === d.id && "questa"].filter(Boolean).map(esc).join(" · ")}</small></button>
        <button type="button" class="more" data-open="${esc(r.id)}">Apri</button></li>`
        : `<li style="--c:var(--line)"><a href="https://www.openstreetmap.org/relation/${r.relation}" target="_blank" rel="noopener">Relazione ${r.relation}</a><small>Non è nei dati del sito: fuori dall'Italia, o non è una linea</small></li>`)).join("")}</ul>
      <div class="editors"><button type="button" class="ed" data-josm>Apri In JOSM</button>${osm}</div>`;
    const drawn = m.routes.map((r, n) => ({ r, n })).filter(({ r }) => r.geometry);
    const draw = (list) => {
      map.getSource("sel-line").setData(fc(list.map(({ r, n }) => ({ type: "Feature", properties: { color: color(n), offset: list.length > 1 ? 3 : 0 }, geometry: r.geometry }))));
      fitPoints(list.flatMap(({ r }) => r.geometry.coordinates.flat()));
    };
    map.getSource("sel-stops").setData(empty);
    map.getSource("sel-issues").setData(empty);
    draw(drawn);
    const only = box.querySelectorAll("[data-only]");
    only.forEach((b) => b.addEventListener("click", () => {
      const on = b.getAttribute("aria-pressed") !== "true";
      only.forEach((x) => x.setAttribute("aria-pressed", String(on && x === b)));
      draw(on ? drawn.filter(({ n }) => n === Number(b.dataset.only)) : drawn);
    }));
    box.querySelectorAll("[data-open]").forEach((b) => b.addEventListener("click", () => openRoute(b.dataset.open, null, null, true)));
    box.querySelector("[data-josm]").addEventListener("click", (e) => toJOSM(e.currentTarget, id));
  }

  const CHANGED = "<div>La relazione è cambiata su OSM dopo l'ultimo controllo. Riprova fra un'ora, quando il sito l'avrà controllata di nuovo.</div>";
  async function convert(d, box, loaded, choice = {}) { // choice: { termini, single } scelti a mano
    const C = window.PTV2, wait = (text) => { box.innerHTML = `<div class="muted" role="status">${text}</div>`; };
    const here = () => box.isConnected; // intanto si può tornare indietro o chiudere
    try {
      wait("Scarico la relazione da OpenStreetMap…");
      loaded ??= await C.load(d.osm.id);
      if (!here()) return;
      if (loaded.data.relation.version !== d.osm.version) {
        box.innerHTML = CHANGED;
        return;
      }
      wait("Cerco il percorso delle due direzioni…");
      const r = await C.convert(loaded.data, { masters: loaded.masters, fetchRoads: C.fetchRoads, ...choice });
      if (here()) showConversion(d, box, loaded, r, choice);
    } catch (err) {
      if (!here()) return;
      box.innerHTML = err instanceof C.Refusal ? `<div>Non si può convertire in automatico. ${esc(err.message)}</div>`
        : `<div>OpenStreetMap non risponde.</div><button type="button" class="more" data-convert>Riprova</button>`;
      box.querySelector("[data-convert]")?.addEventListener("click", () => convert(d, box, loaded, choice));
    }
  }

  // Una fermata può avere la banchina, il punto sulla strada o tutti e due.
  const stopCount = (list) => { const n = list.filter((s) => s.platform).length; return Math.max(n, list.length - n); };
  function showConversion(d, box, loaded, r, choice) {
    const C = window.PTV2, { termini } = choice, two = r.trips.length === 2, incomplete = r.warnings.some((w) => ["gap", "unused", "one_way"].includes(w.code));
    const names = two ? ["Andata", "Ritorno"] : [r.circular ? "Circolare" : "Direzione Unica"];
    map.getSource("sel-line").setData(fc(r.trips.map((t, n) => ({ type: "Feature", properties: { color: TRIP_COLOR[n], offset: two ? 3 : 0 }, geometry: { type: "MultiLineString", coordinates: t.lines } }))));
    map.getSource("sel-issues").setData(empty);
    if (!termini) fitPoints(r.trips.flatMap((t) => t.lines.flat()));
    const places = (w) => w.places || (w.at ? [w.at] : null);
    const done = [r.repaired.length && plural(r.repaired.length, "tratto spostato sulla strada giusta (rotatorie, sensi unici)", "tratti spostati sulla strada giusta (rotatorie, sensi unici)"),
      r.corrected && plural(r.corrected, "ruolo contrario al senso unico corretto", "ruoli contrari al senso unico corretti")].filter(Boolean);
    const options = (k) => r.stops.map((s, i) => `<option value="${i}"${termini?.[k] === i ? " selected" : ""}>${esc(C.stopName(s) || `Fermata ${s.m.ref}`)}</option>`).join("");
    box.innerHTML = `${incomplete ? '<div class="ptv2-warn"><b>Risultato incompleto.</b> Il percorso non è tutto ricostruibile: prima di caricare il file inserisci in JOSM le strade giuste nei punti qui sotto.</div>' : ""}
      <ul class="trips">${r.trips.map((t, n) => `<li style="--c:${TRIP_COLOR[n]}"><b>${names[n]}</b> ${esc(t.from || "?")} → ${esc(t.to || "?")}<small>${metres(Math.round(t.length))}, ${plural(stopCount(t.stops), "fermata", "fermate")}</small></li>`).join("")}</ul>
      <div class="editors"><button type="button" class="ed primary" data-osc>${incomplete ? "Scarica .osc Incompleto" : "Scarica .osc"}</button></div>
      ${done.length ? `<div class="small-note">Corretto: ${done.join("; ")}.${r.repaired.length ? ' <button type="button" class="more" data-fixed>Mostra</button>' : ""}</div>` : ""}
      ${r.warnings.length ? `<ul class="issues">${r.warnings.map((w, i) => `<li style="--c:${COLOR[w.code === "gap" ? "error" : "warning"]}"><span class="lv"></span><span class="tx">${esc(w.text)}</span>
        ${places(w) ? `<button type="button" data-warning="${i}">Mostra</button>` : ""}</li>`).join("")}</ul>` : ""}
      ${r.stops.length > 1 ? `<details class="termini"${termini ? " open" : ""}><summary>Percorso sbagliato?</summary>
        ${r.roles || r.circular ? "" : `<div>${two ? "Dalle fermate sembrano esserci tutte e due le direzioni." : "La relazione descrive una direzione sola."}
          <button type="button" class="more" data-single="${two}">${two ? "Tieni Una Direzione" : "Aggiungi Il Ritorno"}</button></div>`}
        <label>Partenza <select>${options(0)}</select></label><label>Arrivo <select>${options(1)}</select></label>
        <button type="button" class="more" data-again>Rifai Il Percorso</button></details>` : ""}
      ${howTo}`;
    box.querySelectorAll("[data-warning]").forEach((b) => b.addEventListener("click", () => showPlaces(places(r.warnings[b.dataset.warning]))));
    box.querySelector("[data-fixed]")?.addEventListener("click", () => showPlaces(r.repaired.map((x) => x.at)));
    const picks = box.querySelectorAll(".termini select");
    if (picks.length && !termini) { // si parte da quelli trovati
      const at = (s) => String(Math.max(0, r.stops.indexOf(s)));
      picks[0].value = at(r.trips[0].stops[0]); picks[1].value = at(r.trips[0].stops[r.trips[0].stops.length - 1]);
    }
    box.querySelector("[data-again]")?.addEventListener("click", () => {
      const l = [...picks].map((p) => Number(p.value));
      if (l[0] !== l[1]) convert(d, box, loaded, { ...choice, termini: l });
    });
    box.querySelector("[data-single]")?.addEventListener("click", (e) => convert(d, box, loaded, { single: e.currentTarget.dataset.single === "true" }));
    box.querySelector("[data-osc]").addEventListener("click", () => save(r.osc, `ptv2-r${d.osm.id}${incomplete ? "-incompleto" : ""}.osc`));
  }
  const howTo = `<details><summary>Come caricarlo su OSM</summary><ol class="small-note muted"><li>Apri il file .osc in JOSM e scarica i membri incompleti.</li>
    <li>Controlla percorso, fermate e nomi.</li><li>Carica da JOSM, con un commento che spiega la modifica.</li></ol></details>`;
  function save(osc, name) {
    const a = document.createElement("a");
    a.href = URL.createObjectURL(new Blob([osc], { type: "application/xml" }));
    a.download = name;
    a.click();
    setTimeout(() => URL.revokeObjectURL(a.href), 60000);
  }

  // ---------------------------------------------------------------- correzioni semplici (fix.js)
  async function openFix(d) {
    const box = openFocus(d, "Correzioni", "[data-fix]");
    box.innerHTML = '<div class="muted" role="status">Scarico la relazione da OpenStreetMap…</div>';
    try {
      const { data } = await window.PTV2.load(d.osm.id);
      if (!box.isConnected) return; // intanto si può tornare indietro o chiudere
      if (data.relation.version !== d.osm.version) { box.innerHTML = CHANGED; return; }
      const r = window.FIX.fix(data), left = r.left.map((x) => `<li style="--c:${COLOR.warning}"><span class="lv"></span><span class="tx">${esc(x)}</span></li>`).join("");
      box.innerHTML = r.changes.length ? `<ul class="issues">${r.changes.map((x) => `<li style="--c:${COLOR.same}"><span class="lv"></span><span class="tx">${esc(x)}</span></li>`).join("")}${left}</ul>
        <div class="editors"><button type="button" class="ed primary" data-osc>Scarica .osc</button></div>
        <div class="small-note muted">Gli altri problemi della relazione restano da sistemare a mano.</div>${howTo}`
        : `<div>Qui non c'è niente che si possa correggere in automatico.</div>${left ? `<ul class="issues">${left}</ul>` : ""}`;
      if (!r.changes.length) return;
      map.getSource("sel-line").setData(fc([{ type: "Feature", properties: { color: TRIP_COLOR[0] }, geometry: { type: "MultiLineString", coordinates: r.lines } }]));
      fitPoints(r.lines.flat());
      box.querySelector("[data-osc]").addEventListener("click", () => save(r.osc, `correzioni-r${d.osm.id}.osc`));
    } catch (err) {
      if (!box.isConnected) return;
      if (!(err instanceof window.PTV2.Refusal)) console.error(err);
      box.innerHTML = err instanceof window.PTV2.Refusal ? `<div>${esc(err.message)}</div>` : "<div>OpenStreetMap non risponde, riprova fra poco.</div>";
    }
  }

  function wire(d) {
    const box = document.getElementById("sheet-body");
    box.querySelector("[data-convert]")?.addEventListener("click", () => convert(d, openFocus(d, "Conversione In PTv2", "[data-convert]")));
    box.querySelector("[data-fix]")?.addEventListener("click", () => openFix(d));
    box.querySelectorAll("[data-master]").forEach((b) => b.addEventListener("click", () => openMaster(d, Number(b.dataset.master))));
    box.querySelectorAll("[data-issue]").forEach((b) => b.addEventListener("click", () => showPlaces(d.issues[b.dataset.issue].at)));
    box.querySelectorAll("[data-stop]").forEach((li) => li.addEventListener("click", () => { const s = d.stops[li.dataset.stop]; showPlaces([s.at || s.fat]); }));
    box.querySelector("#josm")?.addEventListener("click", (e) => toJOSM(e.currentTarget, d.osm.id));
  }
  async function toJOSM(button, relation) {
    try {
      await fetch(`http://127.0.0.1:8111/load_object?${new URLSearchParams({ objects: `r${relation}`, relation_members: "true" })}`, { mode: "no-cors" });
      flash(button, "Inviata a JOSM");
    } catch (err) {
      flash(button, "JOSM non risponde");
    }
  }

  // ---------------------------------------------------------------- fonti
  const feedsEl = document.getElementById("feeds");
  feedsEl.addEventListener("toggle", async () => {
    if (!feedsEl.open || feedsEl.dataset.loaded) return;
    const body = document.getElementById("feeds-body");
    try {
      const { feeds } = await UI.getJSON(`${API}/v1/feeds`);
      feedsEl.dataset.loaded = "1";
      feeds.sort((a, b) => (b.audit?.relations || 0) - (a.audit?.relations || 0) || a.name.localeCompare(b.name));
      const pct = (r) => (r?.total ? PCT.format(r.ok / r.total) : null);
      body.innerHTML = feeds.map((f) => {
        const a = f.audit;
        const facts = [f.stats && `${plural(f.stats.lines, "linea", "linee")}, ${plural(f.stats.stops, "fermata", "fermate")}`,
          a?.relations && `${plural(a.relations, "relazione trovata", "relazioni trovate")}`, pct(a?.stops) && `fermate presenti ${pct(a.stops)}`,
          pct(a?.stop_names) && `nomi uguali ${pct(a.stop_names)}`].filter(Boolean).join(" · ");
        return `<details><summary>${esc(f.name)} <span class="muted">${esc(f.area)}</span></summary>
          ${f.disabled ? "<p>Non usata.</p>" : `<p>${facts || "Non ancora caricata"}</p>`}${flagsHTML(f.trust)}
          ${f.note ? `<p>${esc(f.note)}</p>` : ""}
          <p><a href="${esc(f.page)}" target="_blank" rel="noopener">${f.source === "nap" ? "CCISS" : "BusOne"}</a>${f.checked_at ? `, controllata il ${DAY_FMT.format(new Date(f.checked_at))}` : ""}${f.error ? ", ultimo aggiornamento non riuscito" : ""}</p></details>`;
      }).join("");
    } catch (err) {
      body.textContent = UI.errorText(err);
    }
  });

  // ---------------------------------------------------------------- stato e totali
  const fmtDate = (s) => (s ? DATE_FMT.format(new Date(s)) : "sconosciuto");
  async function loadStatus() {
    try {
      const s = await UI.getJSON(`${API}/v1/status`);
      const errors = Object.keys(s.errors || {});
      let state = "ok", text = "Dati aggiornati";
      if (errors.length) { state = "bad"; text = "Problema di aggiornamento: " + errors.join(", "); }
      else if (s.osm?.status !== "ready") { state = "updating"; text = "Importazione dei dati OSM in corso"; }
      else if (!s.build) { state = "updating"; text = "Primo confronto in corso"; }
      else if (s.feeds.loaded + s.feeds.failed < s.feeds.total) { state = "updating"; text = `Orari caricati: ${s.feeds.loaded} su ${s.feeds.total}`; }
      UI.setStatus(state, text, `<div>Dati OSM aggiornati al: ${fmtDate(s.osm?.timestamp)}</div>
        <div>Ultimo confronto: ${fmtDate(s.build?.built_at)}</div>
        <div>Orari caricati: ${s.feeds.loaded} su ${s.feeds.total}, ultimo controllo ${fmtDate(s.feeds.checked_at)}</div>`);
    } catch (err) {
      UI.setStatus("bad", "API non raggiungibile", `<div>${esc(API)}</div>`);
    }
  }
  async function loadStats() {
    try {
      const s = await UI.getJSON(`${API}/v1/stats`);
      const set = (key, n) => { legendItems[key].querySelector(".lg-n").textContent = NUM.format(n || 0); };
      for (const [t] of MATCH) set("m:" + t, s.matches?.[t]);
      for (const [t] of HEALTH) set("h:" + t, t === "none" ? s.matches?.feed_only : s.health?.[t]);
      for (const [t, list] of MODES) set("k:" + t, list.reduce((n, m) => n + (s.modes?.[m] || 0), 0));
      if (s.schemes) for (const [t] of SCHEMES) set("s:" + t, s.schemes[t]);
      const chosen = issueEl.value;
      issueEl.length = 1;
      for (const [code, n] of Object.entries(s.issues || {}).sort((a, b) => b[1] - a[1]))
        if (ISSUES[code]) issueEl.add(new Option(`${ISSUES[code][0]} (${NUM.format(n)})`, code));
      issueEl.value = chosen;
    } catch (err) { /* i totali sono facoltativi */ }
  }
  loadStatus();
  loadStats();
  setInterval(() => { loadStatus(); loadStats(); }, 5 * 60 * 1000);
})();
