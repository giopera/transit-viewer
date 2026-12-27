/* Da PTv1 (una relazione per andata e ritorno, con i ruoli forward/backward) a
   PTv2 (una relazione per direzione, raccolte in una route_master).
   Tutto avviene nel browser e nessuna modifica parte da qui: il risultato è un
   file .osc da controllare e caricare. Usa solo dati OSM, mai gli orari.
   Senza dipendenze, così gira anche nei test (tests/). */
(function (root) {
  "use strict";

  // Motivo per cui una relazione non si può convertire, da mostrare a chi la guarda.
  class Refusal extends Error {}
  const refuse = (text) => { throw new Refusal(text); };

  const ROAD = ["bus", "trolleybus", "share_taxi"];
  const MODE = { bus: "Bus", trolleybus: "Filobus", share_taxi: "Taxi collettivo", tram: "Tram", light_rail: "Metrotranvia", subway: "Metropolitana",
    train: "Treno", funicular: "Funicolare", monorail: "Monorotaia", ferry: "Traghetto" };
  const REPAIR_MAX = 600; // metri: oltre, un tratto in cui un verso è vietato non è più un caso semplice
  const REPAIRS = 20; // richieste a OSM per relazione

  // ------------------------------------------------------------ geometria
  const RAD = Math.PI / 180, M = 111195;
  const metres = (a, b) => Math.hypot((b[0] - a[0]) * Math.cos(((a[1] + b[1]) / 2) * RAD), b[1] - a[1]) * M;
  // Distanza di p dal segmento ab, dove cade, e il lato: 1 a destra di chi va da a a b, -1 a sinistra.
  function toSegment(p, a, b) {
    const k = Math.cos(p[1] * RAD) * M, bx = (b[0] - a[0]) * k, by = (b[1] - a[1]) * M, px = (p[0] - a[0]) * k, py = (p[1] - a[1]) * M;
    const len = bx * bx + by * by, t = len ? Math.max(0, Math.min(1, (px * bx + py * by) / len)) : 0;
    return { dist: Math.hypot(px - t * bx, py - t * by), t, side: bx * py - by * px <= 0 ? 1 : -1 };
  }

  // ------------------------------------------------------------ lettura
  const STOP_ROLE = /stop|platform|station|^start$|^end$|hail_and_ride/;
  const isStop = (t) => !!t && (!!t.public_transport || ["bus_stop", "platform"].includes(t.highway) || ["bus_station", "ferry_terminal"].includes(t.amenity)
    || ["tram_stop", "station", "halt", "stop", "platform"].includes(t.railway));

  // Verso in cui il mezzo può percorrere la way: 1, -1 o 0 (entrambi).
  function oneway(tags, mode) {
    const t = tags || {};
    if (!ROAD.includes(mode)) return 0;
    if (["oneway:bus", "oneway:psv", "bus:oneway"].some((k) => t[k] === "no")) return 0;
    if (Object.keys(t).some((k) => (/^busway/.test(k) && /opposite/.test(t[k])) || /^(bus|psv|lanes:bus|lanes:psv):backward$/.test(k))) return 0;
    if (t.oneway === "-1") return -1;
    return ["yes", "true", "1"].includes(t.oneway) || ["roundabout", "circular"].includes(t.junction) || t.highway === "motorway" ? 1 : 0;
  }

  // Strade dove un bus può passare, per correggere i tratti vietati.
  function drivable(t) {
    if (!t || !/^(motorway|trunk|primary|secondary|tertiary|unclassified|residential|living_street|service|busway|bus_guideway|road)(_link)?$/.test(t.highway || "")) return false;
    if ([t.bus, t.psv].some((v) => ["yes", "designated", "official"].includes(v))) return true;
    if ([t.bus, t.psv].includes("no") || ["parking_aisle", "driveway", "drive-through"].includes(t.service)) return false;
    return ![t.motor_vehicle, t.vehicle, t.access].some((v) => ["no", "private", "destination", "delivery", "customers", "permit"].includes(v));
  }

  /* data: { relation: {id, version, tags, members: [{type, ref, role}]}, ways: Map(id → {nodes, tags}),
     nodes: Map(id → {lon, lat, tags}), centres: Map(id → [lon, lat]) delle relazioni membro } */
  function read({ relation, ways, nodes, centres }) {
    const mode = relation.tags.route, path = [], stops = [];
    let corrected = 0;
    for (const m of relation.members) {
      const role = m.role || "";
      if (m.type === "way") {
        const w = ways.get(m.ref);
        if (!w || w.nodes.length < 2 || w.nodes.some((n) => !nodes.has(n))) refuse("Mancano alcune way della relazione.");
        const area = [w.tags?.public_transport, w.tags?.highway, w.tags?.railway].includes("platform");
        if (STOP_ROLE.test(role) || area) {
          const pts = w.nodes.map((n) => nodes.get(n));
          stops.push({ m, tags: w.tags || {}, at: [pts.reduce((s, p) => s + p.lon, 0) / pts.length, pts.reduce((s, p) => s + p.lat, 0) / pts.length], platform: true });
          continue;
        }
        const role2 = { "": 0, both: 0, route: 0, forward: 1, backward: -1 }[role];
        if (role2 === undefined) refuse(`Una way ha il ruolo «${role}», che non si sa convertire.`);
        const legal = oneway(w.tags, mode);
        const closed = w.nodes[0] === w.nodes[w.nodes.length - 1];
        if (role2 && legal && role2 !== legal && !closed) corrected++; // vale il senso unico della strada
        path.push({ id: m.ref, nodes: w.nodes, dir: legal || role2, closed, xy: w.nodes.map((n) => [nodes.get(n).lon, nodes.get(n).lat]) });
      } else {
        const n = m.type === "node" ? nodes.get(m.ref) : null;
        const at = n ? [n.lon, n.lat] : centres?.get(m.ref);
        if (!at) refuse("Mancano alcuni membri della relazione.");
        const tags = n?.tags || {};
        if (!STOP_ROLE.test(role) && !isStop(tags)) refuse(`Il membro ${m.type} ${m.ref} non è né una strada né una fermata.`);
        const platform = m.type === "relation" || (tags.public_transport ? tags.public_transport === "platform" : /platform/.test(role) || tags.highway === "bus_stop");
        stops.push({ m, tags, at, platform });
      }
    }
    if (!path.length) refuse("La relazione non ha strade.");
    return { mode, road: ROAD.includes(mode), path, stops, corrected };
  }

  // ------------------------------------------------------------ percorso
  // Un tratto (run) è una way percorsa dal nodo i al nodo j; gap: prima di lui manca un pezzo.
  const run = (w, i, j) => ({ id: w.id, w, i, j });
  const start = (r) => r.w.nodes[r.i], finish = (r) => r.w.nodes[r.j];
  function points(r) {
    const out = [], n = r.w.nodes.length;
    if (r.w.closed) { // sulla rotatoria si gira nel verso della way
      const step = r.w.dir < 0 ? -1 : 1;
      let k = r.i;
      for (let c = 0; c <= n; c++) {
        out.push(k);
        if (c && r.w.nodes[k] === r.w.nodes[r.j]) break;
        k = (k + step + (n - 1)) % (n - 1);
      }
    } else for (let k = r.i; r.i <= r.j ? k <= r.j : k >= r.j; k += r.i <= r.j ? 1 : -1) out.push(k);
    return out.map((k) => r.w.xy[k]);
  }
  const lengthOf = (xy) => xy.reduce((s, p, i) => (i ? s + metres(xy[i - 1], p) : 0), 0);
  const lineOf = (runs) => runs.map(points);

  /* Se i ruoli tornano, esiste un solo giro che usa ogni way una volta per verso:
     è il percorso esatto, anche con anelli e deviazioni. Le way chiuse sono un punto. */
  function exact(path) {
    const hub = new Map(), key = (n) => hub.get(n) ?? n;
    for (const w of path) if (w.closed) for (const n of w.nodes) hub.set(n, hub.get(n) ?? w);
    const arcs = [];
    for (const w of path) {
      if (w.closed) continue;
      const add = (d) => { const i = d > 0 ? 0 : w.nodes.length - 1; arcs.push({ w, d, i, j: w.nodes.length - 1 - i, from: key(w.nodes[i]), to: key(w.nodes[w.nodes.length - 1 - i]) }); };
      if (w.dir) add(w.dir); else { add(1); add(-1); }
    }
    if (!arcs.length) return null;
    const balance = new Map(), out = new Map();
    for (const a of arcs) {
      balance.set(a.from, (balance.get(a.from) || 0) + 1);
      balance.set(a.to, (balance.get(a.to) || 0) - 1);
      if (!out.has(a.from)) out.set(a.from, []);
      out.get(a.from).push(a);
    }
    const off = [...balance].filter(([, v]) => v);
    const open = off.length === 2 && off.every(([, v]) => Math.abs(v) === 1);
    if (off.length && !open) return null;

    const first = open ? off.find(([, v]) => v > 0)[0] : arcs[0].from;
    const used = new Set(), walk = [], found = new Map();
    let work = 0;
    (function go(node) {
      if (found.size >= 8 || ++work > 20000) return;
      if (walk.length === arcs.length) {
        found.set(walk.map((a) => a.w.id * a.d).join(), walk.slice());
        return;
      }
      const free = (out.get(node) || []).filter((a) => !used.has(a)), last = walk[walk.length - 1];
      const on = last ? free.filter((a) => a.w.id !== last.w.id) : free; // si inverte solo dove non si può proseguire
      for (const a of on.length ? on : free) {
        used.add(a); walk.push(a);
        go(a.to);
        used.delete(a); walk.pop();
      }
    })(first);
    if (!found.size || work > 20000) return null;
    // Più ordini possibili: quello più vicino all'ordine dei membri.
    const pos = new Map(path.map((w, i) => [w, i]));
    const score = (l) => l.reduce((s, a, i) => s + (i && Math.abs(pos.get(a.w) - pos.get(l[i - 1].w)) === 1 ? 1 : 0), 0);
    const best = [...found.values()].sort((a, b) => score(b) - score(a))[0];
    return { arcs: best, open, choices: found.size, hub };
  }

  /* Una direzione sola: le way senza verso si percorrono nell'ordine in cui sono elencate.
     Il verso lo dice la way seguente, o la precedente per l'ultima; se non basta, le fermate. */
  function orient(path, stops) {
    const ends = (w) => (w.closed ? w.nodes : [w.nodes[0], w.nodes[w.nodes.length - 1]]);
    return path.map((w, k) => {
      if (w.dir || w.closed) return w;
      const [a, b] = ends(w), next = path[k + 1] ? ends(path[k + 1]) : [], prev = path[k - 1] ? ends(path[k - 1]) : [];
      if (next.includes(b) !== next.includes(a)) return { ...w, dir: next.includes(b) ? 1 : -1 };
      if (prev.includes(a) !== prev.includes(b)) return { ...w, dir: prev.includes(a) ? 1 : -1 };
      const first = stops[0]?.at, last = stops[stops.length - 1]?.at, [p, q] = [w.xy[0], w.xy[w.xy.length - 1]];
      return { ...w, dir: first && metres(first, q) + metres(last, p) < metres(first, p) + metres(last, q) ? -1 : 1 };
    });
  }

  // Se le way sono già in fila, il percorso è l'elenco dei membri. Altrimenti null.
  function inOrder(path) {
    const runs = [];
    let at = null;
    for (const [k, w] of path.entries()) {
      const end = w.nodes.length - 1;
      let i, j;
      if (w.closed) {
        const next = path[k + 1], out = next && w.nodes.findIndex((n) => (next.closed ? next.nodes : [next.nodes[0], next.nodes[next.nodes.length - 1]]).includes(n));
        i = at === null ? 0 : w.nodes.indexOf(at);
        j = next ? out : i;
      } else {
        i = at === null ? (w.dir < 0 ? end : 0) : at === w.nodes[0] ? 0 : at === w.nodes[end] ? end : -1;
        j = end - i;
        if (w.dir && i >= 0 && (j - i) * w.dir < 0) return null; // contromano
      }
      if (i < 0 || j < 0) return null;
      runs.push(run(w, i, j));
      at = w.nodes[j];
    }
    return runs;
  }

  // Gli archi diventano tratti, con le rotatorie attraversate.
  function toRuns(arcs, hub) {
    const out = [];
    arcs.forEach((a, n) => {
      const p = arcs[n - 1];
      if (p) {
        const u = p.w.nodes[p.j], v = a.w.nodes[a.i], h = hub.get(u);
        if (h && u !== v && h.nodes.includes(u) && h.nodes.includes(v)) out.push(run(h, h.nodes.indexOf(u), h.nodes.indexOf(v)));
        else if (h && u === v && h.nodes.includes(u) && p.w.id === a.w.id) out.push(run(h, h.nodes.indexOf(u), h.nodes.indexOf(u))); // inversione alla rotatoria
      }
      out.push(run(a.w, a.i, a.j));
    });
    return out;
  }

  class Heap {
    constructor() { this.a = []; }
    push(k, v) {
      const a = this.a; let i = a.push([k, v]) - 1;
      while (i && a[(i - 1) >> 1][0] > a[i][0]) { const p = (i - 1) >> 1; [a[p], a[i]] = [a[i], a[p]]; i = p; }
    }
    pop() {
      const a = this.a, top = a[0], last = a.pop();
      if (a.length) {
        a[0] = last;
        for (let i = 0; ;) {
          let c = 2 * i + 1;
          if (c >= a.length) break;
          if (c + 1 < a.length && a[c + 1][0] < a[c][0]) c++;
          if (a[c][0] >= a[i][0]) break;
          [a[c], a[i]] = [a[i], a[c]]; i = c;
        }
      }
      return top;
    }
    get size() { return this.a.length; }
  }

  /* Percorso più breve da un nodo a un altro, nodo per nodo. Con wrong si può anche
     andare nel verso vietato, che costa molto e viene segnato. */
  function route(ways, from, to, { wrong = false, max = Infinity } = {}) {
    const next = new Map();
    const link = (a, b, x) => { if (!next.has(a)) next.set(a, []); next.get(a).push({ to: b, ...x }); };
    for (const w of ways) for (let k = 1; k < w.nodes.length; k++) {
      const len = metres(w.xy[k - 1], w.xy[k]) + 0.01;
      const fine = { w, len, bad: false }, bad = { w, len, bad: true };
      if (w.dir >= 0) link(w.nodes[k - 1], w.nodes[k], { ...fine, i: k - 1, j: k }); else if (wrong) link(w.nodes[k - 1], w.nodes[k], { ...bad, i: k - 1, j: k });
      if (w.dir <= 0) link(w.nodes[k], w.nodes[k - 1], { ...fine, i: k, j: k - 1 }); else if (wrong) link(w.nodes[k], w.nodes[k - 1], { ...bad, i: k, j: k - 1 });
    }
    const best = new Map([[from, 0]]), came = new Map(), heap = new Heap();
    heap.push(0, from);
    while (heap.size) {
      const [c, n] = heap.pop();
      if (n === to) break;
      if (c > best.get(n) || c > max) continue;
      for (const x of next.get(n) || []) {
        const d = c + x.len * (x.bad ? 6 : 1);
        if (d < (best.get(x.to) ?? Infinity)) { best.set(x.to, d); came.set(x.to, { n, x }); heap.push(d, x.to); }
      }
    }
    if (from === to || !came.has(to) || best.get(to) > max) return null;
    const steps = [];
    for (let n = to; n !== from; n = came.get(n).n) steps.push(came.get(n).x);
    steps.reverse();
    const runs = [];
    let last = null;
    for (const s of steps) {
      if (last && last.w.id === s.w.id && last.bad === s.bad && (last.j === s.i || last.w.closed)) { last.j = s.j; last.len += s.len; }
      else runs.push(last = { id: s.w.id, w: s.w, i: s.i, j: s.j, bad: s.bad, len: s.len });
    }
    return { runs, length: steps.reduce((t, s) => t + s.len, 0) };
  }

  // Percorso che passa per certe way, ciascuna in un verso: via è la lista, in ordine.
  function through(ways, from, to, via) {
    const runs = [];
    let at = from, length = 0;
    for (const v of [...via, null]) {
      const next = v ? v.w.nodes[v.i] : to;
      if (at !== next) {
        const r = route(ways, at, next, { wrong: true });
        if (!r) return null;
        runs.push(...r.runs); length += r.length;
      }
      if (v) { const len = lengthOf(v.w.xy); runs.push({ ...run(v.w, v.i, v.j), bad: false, len }); length += len; at = v.w.nodes[v.j]; }
    }
    // Tratti consecutivi della stessa way, nello stesso verso, sono uno solo.
    const out = [];
    for (const r of runs) {
      const p = out[out.length - 1];
      if (p && p.w.id === r.w.id && p.bad === r.bad && !r.w.closed && p.j === r.i && (p.j - p.i) * (r.j - r.i) > 0) { p.j = r.j; p.len += r.len; } else out.push({ ...r });
    }
    return { runs: out, length };
  }
  const badLength = (r) => r.runs.reduce((s, x) => s + (x.bad ? x.len : 0), 0);
  const passes = (r) => { const c = new Map(); for (const x of r.runs) if (!x.w.closed) { const k = x.w.id + (x.i < x.j ? "+" : "-"); c.set(k, (c.get(k) || 0) + 1); } return c; };

  /* Il percorso più breve salta anelli e deviazioni: si rimettono, una alla volta, le
     strade rimaste fuori, dove allungano poco e non fanno rifare la stessa strada. */
  function detours(ways, ends, list) {
    const via = list.map(() => []);
    const skipped = new Set();
    for (let n = 0; n < 40; n++) {
      const used = new Set(list.flatMap((r) => r.runs.map((x) => x.id)));
      const lost = ways.filter((w) => !w.closed && !used.has(w.id) && !skipped.has(w.id)).map((w) => ({ w, len: lengthOf(w.xy) })).sort((a, b) => b.len - a.len);
      if (!lost.length || lost[0].len < 5) break;
      const { w } = lost[0];
      let best = null;
      list.forEach((r, t) => {
        const seen = passes(r), old = badLength(r);
        for (const d of w.dir ? [w.dir] : [1, -1]) for (let at = 0; at <= via[t].length; at++) {
          const v = { w, i: d > 0 ? 0 : w.nodes.length - 1, j: d > 0 ? w.nodes.length - 1 : 0 };
          const l = [...via[t].slice(0, at), v, ...via[t].slice(at)], x = through(ways, ends[t][0], ends[t][1], l);
          if (!x || badLength(x) > old + 1) continue;
          let again = false;
          for (const [k, c] of passes(x)) if (c > Math.max(1, seen.get(k) || 0)) again = true;
          if (again) continue;
          const gained = lost.reduce((s, q) => s + (x.runs.some((y) => y.id === q.w.id) ? q.len : 0), 0), more = x.length - r.length;
          if (gained < 0.4 * more) continue;
          if (!best || gained - 0.5 * more > best.value) best = { value: gained - 0.5 * more, t, l, x };
        }
      });
      if (best) { list[best.t] = best.x; via[best.t] = best.l; } else skipped.add(w.id);
    }
    return list;
  }

  /* Dove la direzione non può usare la stessa strada dell'altra (rotatorie spezzate in archi,
     carreggiate separate, brevi sensi unici) si cerca il passaggio giusto fra le strade vicine.
     Se il tratto è lungo o il giro è troppo largo, resta un buco da completare a mano. */
  async function repair(runs, ctx, warnings, label) {
    const out = [];
    for (let k = 0; k < runs.length;) {
      if (!runs[k].bad) { out.push(runs[k++]); continue; }
      let e = k, len = 0;
      while (e < runs.length && (runs[e].bad || (runs[e].len < 25 && e + 1 < runs.length && runs[e + 1].bad))) len += runs[e++].len;
      const bad = runs.slice(k, e), a = start(bad[0]), b = finish(bad[bad.length - 1]);
      const pa = points(bad[0])[0], pb = points(bad[bad.length - 1]).pop();
      let fixed = null;
      if (ctx.road && len <= REPAIR_MAX && ctx.fetchRoads && ctx.repairs < REPAIRS) {
        ctx.repairs++;
        const pad = Math.max(120, len * 0.6) / M, lon = pad / Math.cos(pa[1] * RAD), xs = bad.flatMap(points);
        const box = [Math.min(...xs.map((p) => p[0])) - lon, Math.min(...xs.map((p) => p[1])) - pad, Math.max(...xs.map((p) => p[0])) + lon, Math.max(...xs.map((p) => p[1])) + pad];
        const near = await ctx.fetchRoads(box);
        const own = new Map(ctx.path.map((w) => [w.id, w])); // delle way della relazione vale il verso già noto
        const roads = [];
        for (const [id, w] of near.ways) {
          if (own.has(id)) roads.push(own.get(id));
          else if (drivable(w.tags) && w.nodes.length > 1 && w.nodes.every((n) => near.nodes.has(n)))
            roads.push({ id, nodes: w.nodes, dir: oneway(w.tags, ctx.mode), closed: w.nodes[0] === w.nodes[w.nodes.length - 1], xy: w.nodes.map((n) => [near.nodes.get(n).lon, near.nodes.get(n).lat]), added: true });
        }
        fixed = route(roads, a, b, { max: Math.max(200, 2.5 * len + 120) });
      }
      if (fixed) {
        out.push(...fixed.runs);
        ctx.repaired.push({ at: mid(pa, pb), added: [...new Set(fixed.runs.filter((r) => r.w.added).map((r) => r.id))] });
      } else {
        warnings.push({ code: "gap", at: mid(pa, pb), trip: label,
          text: `${label}: manca un tratto di circa ${round(len)}, dove questa direzione non può usare la strada dell'altra. Inserisci il percorso giusto.` });
        if (e < runs.length) runs[e] = { ...runs[e], gap: true };
        else if (out.length) out[out.length - 1] = { ...out[out.length - 1], cut: true };
      }
      k = e;
    }
    return out;
  }
  const mid = (a, b) => [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2];
  const round = (m) => (m >= 950 ? `${(m / 1000).toFixed(1).replace(".", ",")} km` : `${Math.max(10, Math.round(m / 10) * 10)} m`);

  // ------------------------------------------------------------ capolinea e fermate
  const plain = (s) => (s || "").normalize("NFD").replace(/[̀-ͯ]/g, "").toLowerCase().replace(/[^a-z0-9]+/g, " ").trim();
  const GENERIC = new Set("via viale piazza piazzale corso largo strada di del della dei delle da al alla il la le lo san santa capolinea fermata".split(" "));
  function sameName(a, b) {
    a = plain(a); b = plain(b);
    if (!a || !b) return false;
    if (a === b) return true;
    const wa = a.split(" ").filter((w) => !GENERIC.has(w)), wb = b.split(" ").filter((w) => !GENERIC.has(w));
    const [s, l] = wa.length <= wb.length ? [wa, wb] : [wb, wa];
    return s.length > 0 && s.every((w) => l.includes(w));
  }
  const stopName = (s) => s?.tags.name || "";

  // Il nodo del percorso più vicino a una fermata.
  function nodeNear(path, at) {
    let best = null, d = Infinity;
    for (const w of path) w.xy.forEach((p, i) => { const x = metres(p, at); if (x < d) { d = x; best = w.nodes[i]; } });
    return best;
  }

  // Coppie di capolinea possibili: quella dei tag from e to, e le estremità più lontane.
  function termini(p, tags, chosen) {
    // Le estremità: nodi in fondo a una sola way.
    const count = new Map(), xy = new Map();
    for (const w of p.path) w.nodes.forEach((n, i) => { count.set(n, (count.get(n) || 0) + (i && i < w.nodes.length - 1 ? 2 : 1)); xy.set(n, w.xy[i]); });
    const tips = [...count].filter(([, c]) => c === 1).map(([node]) => ({ node, at: xy.get(node) }));
    // Se il capolinea è vicino a un'estremità, il percorso arriva fin là.
    const near = (s) => ({ at: s.at, node: tips.find((t) => metres(t.at, s.at) < 150)?.node ?? nodeNear(p.path, s.at) });
    if (chosen) return [chosen.map((i) => near(p.stops[i]))];
    const byName = (v) => p.stops.find((s) => plain(stopName(s)) === plain(v)) || p.stops.find((s) => sameName(stopName(s), v));
    const far = (list) => {
      let best = null, d = 0;
      for (let i = 0; i < list.length; i++) for (let j = i + 1; j < list.length; j++) { const x = metres(list[i].at, list[j].at); if (x > d) { d = x; best = [list[i], list[j]]; } }
      return best;
    };
    const named = sameName(tags.from, tags.to) ? [] : [byName(tags.from), byName(tags.to)];
    const all = [named[0] && named[1] && metres(named[0].at, named[1].at) > 150 && named.map(near), far(tips), far(p.stops.map(near)),
      far(p.path.map((w) => ({ at: w.xy[0], node: w.nodes[0] })))];
    return all.filter((x) => x && x[0].node !== x[1].node);
  }

  // Da dove parte la prima way a dove arriva l'ultima.
  function firstLast(path) {
    const a = path[0], b = path[path.length - 1];
    return [{ node: a.nodes[a.dir < 0 ? a.nodes.length - 1 : 0] }, { node: b.nodes[b.dir < 0 ? 0 : b.nodes.length - 1] }];
  }

  // Dove una fermata cade lungo una direzione.
  function locate(stop, trip) {
    let best = null, along = 0;
    const hits = [];
    for (const xy of trip.lines) for (let i = 1; i < xy.length; i++) {
      const s = toSegment(stop.at, xy[i - 1], xy[i]), len = metres(xy[i - 1], xy[i]);
      hits.push({ dist: s.dist, side: s.side, pos: along + s.t * len });
      along += len;
    }
    for (const h of hits) if (!best || h.dist < best.dist - 0.01) best = h;
    // Passaggi quasi alla stessa distanza (la strada fatta due volte): meglio quello con la palina a destra.
    return hits.filter((h) => h.dist < best.dist + 1.5 && h.side === 1).sort((a, b) => a.dist - b.dist)[0] || best;
  }

  function assign(p, trips, warnings) {
    const limit = p.road ? 60 : 250;
    for (const t of trips) { t.lines = lineOf(t.runs); t.length = t.lines.reduce((s, l) => s + lengthOf(l), 0); t.nodes = new Set(t.runs.flatMap((r) => r.w.nodes)); t.stops = []; }
    for (const s of p.stops) {
      const at = trips.map((t) => ({ t, ...locate(s, t) }));
      let to = at.filter((x) => x.dist <= limit);
      if (!to.length) {
        to = [at.reduce((a, b) => (b.dist < a.dist ? b : a))];
        if (to[0].dist > limit * 2) warnings.push({ code: "stop_far", at: s.at, text: `La fermata «${stopName(s) || s.m.ref}» è lontana dal percorso: controlla in quale direzione va.` });
      } else if (to.length === 2 && p.road) {
        const on = s.m.type === "node" && trips.map((t) => t.nodes.has(s.m.ref));
        if (on && (on[0] || on[1])) to = to.filter((_, i) => on[i]); // sulla strada: vale per chi passa di lì
        else if (Math.abs(to[0].dist - to[1].dist) > 4) to = [to[0].dist < to[1].dist ? to[0] : to[1]]; // carreggiate separate
        else if (to[0].side !== to[1].side && Math.min(to[0].dist, to[1].dist) > 1.5) to = to.filter((x) => x.side === 1); // si guida a destra
      }
      for (const x of to) x.t.stops.push({ s, pos: x.pos });
    }
    if (trips.length === 2) for (const t of trips) {
      // Al capolinea la stessa fermata serve per l'arrivo e per la partenza.
      const other = trips.find((x) => x !== t);
      for (const end of [0, 1]) {
        const here = (x, e) => (e ? x.length - 100 : 100), near = (x, e) => x.stops.filter((q) => (e ? q.pos >= here(x, 1) : q.pos <= here(x, 0)));
        if (near(t, end).length) continue;
        for (const q of near(other, 1 - end)) t.stops.push({ s: q.s, pos: end ? t.length : 0 });
      }
    }
    for (const t of trips) {
      t.stops.sort((a, b) => a.pos - b.pos);
      // Prima la posizione sulla strada, poi la sua banchina.
      const left = t.stops.slice(), out = [];
      while (left.length) {
        const x = left.shift();
        if (x.s.platform) {
          const i = left.findIndex((y) => !y.s.platform && y.pos - x.pos < 40 && metres(y.s.at, x.s.at) < 50 && (!stopName(y.s) || !stopName(x.s) || sameName(stopName(y.s), stopName(x.s))));
          if (i >= 0) out.push(left.splice(i, 1)[0]);
        }
        out.push(x);
      }
      t.stops = out.map((x) => x.s);
    }
  }

  // ------------------------------------------------------------ conversione
  // Senza ruoli: la relazione vale per i due sensi se almeno un quarto delle fermate serve solo
  // l'andata e un quarto solo il ritorno. Senza fermate conta se la route_master ha altre relazioni.
  // Un percorso che torna da dove è partito li comprende già.
  async function bothWays(data, masters) {
    const p = read(data), listed = inOrder(orient(p.path, p.stops));
    if (data.relation.tags.roundtrip === "yes" || (listed && start(listed[0]) === finish(listed[listed.length - 1]))) return false;
    let both;
    try {
      both = await convert(data, { single: false });
    } catch (err) {
      if (err instanceof Refusal) return false;
      throw err;
    }
    if (both.trips.length < 2) return false;
    if (!both.stops.length) return !masters.some((m) => m.members.some((x) => x.type === "relation" && x.ref !== data.relation.id));
    const [a, b] = both.trips.map((t) => t.stops);
    const own = (l, other) => l.filter((x) => !other.includes(x)).length;
    return Math.min(own(a, b), own(b, a)) >= both.stops.length / 4;
  }

  /* options.termini: indici in stops dei due capolinea scelti a mano.
     options.fetchRoads(bbox): le strade di OSM in un riquadro, {ways, nodes}.
     options.masters: le route_master che contengono già la relazione.
     options.single: true una direzione sola, nell'ordine dei membri; false tutte e due.
     Se manca si decide qui: i ruoli forward e backward dicono che ci sono tutte e due;
     senza ruoli lo dicono le fermate, vedi bothWays. */
  async function convert(data, options = {}) {
    const { relation } = data, tags = relation.tags;
    const masters = options.masters || [];
    const roles = relation.members.some((m) => m.type === "way" && ["forward", "backward"].includes(m.role));
    if (!roles && options.single === undefined) return convert(data, { ...options, single: !(await bothWays(data, masters)) });
    const p = read(data), warnings = [], single = !!options.single;
    if (single) p.path = orient(p.path, p.stops);
    const ctx = { ...p, fetchRoads: options.fetchRoads, repairs: 0, repaired: [] };

    let trips = null, circular = false;
    const listed = single && !options.termini && inOrder(p.path);
    if (listed) {
      trips = [{ runs: listed }];
      circular = tags.roundtrip === "yes" || start(listed[0]) === finish(listed[listed.length - 1]);
    }
    const e = !trips && exact(p.path);
    if (e && !options.termini) {
      const dirs = new Map();
      let total = 0, twice = 0;
      for (const a of e.arcs) { const l = lengthOf(a.w.xy); total += l; if (dirs.has(a.w.id) && dirs.get(a.w.id) !== a.d) twice += 2 * l; dirs.set(a.w.id, a.d); }
      const turns = e.arcs.map((a, i) => (i ? e.arcs[i - 1] : e.open ? null : e.arcs[e.arcs.length - 1])?.w.id === a.w.id ? i : -1).filter((i) => i >= 0);
      if (twice < 0.25 * total && (e.open || !turns.length)) {
        let arcs = e.arcs;
        circular = !e.open;
        if (circular) { // si comincia dalla prima fermata
          const s = p.stops.find((x) => sameName(stopName(x), tags.from)) || p.stops[0];
          const d = (a) => Math.min(...a.w.xy.slice(1).map((q, i) => toSegment(s.at, a.w.xy[i], q).dist));
          const k = s ? arcs.reduce((b, a, i) => (d(a) < d(arcs[b]) ? i : b), 0) : 0;
          arcs = [...arcs.slice(k), ...arcs.slice(0, k)];
        }
        trips = [{ runs: toRuns(arcs, e.hub) }];
      } else if (!e.open && turns.length === 2) {
        const [i, j] = turns;
        trips = [e.arcs.slice(i, j), [...e.arcs.slice(j), ...e.arcs.slice(0, i)]].map((l) => ({ runs: toRuns(l, e.hub) }));
      }
      if (trips && e.choices > 1) warnings.push({ code: "order", text: "Il percorso ripassa da un incrocio e si può leggere in più modi: controlla l'ordine delle strade." });
    }
    if (!trips) {
      const uniq = new Map(); // una way elencata due volte, una per verso, vale per entrambi
      for (const w of p.path) { const x = uniq.get(w.id); uniq.set(w.id, x && x.dir !== w.dir ? { ...w, dir: 0 } : w); }
      const ways = [...uniq.values()], whole = ways.reduce((s, w) => s + lengthOf(w.xy), 0);
      ctx.path = ways;
      const wrong = (r) => badLength(r) / r.length;
      let best = null;
      for (const [a, b] of single && !options.termini ? [firstLast(p.path)] : termini(p, tags, options.termini)) {
        let ends = single ? [[a.node, b.node]] : [[a.node, b.node], [b.node, a.node]], list = ends.map(([x, y]) => route(ways, x, y, { wrong: true }));
        if (list.includes(null)) continue;
        // Quasi tutta contromano: la relazione descrive una direzione sola.
        const k = single || wrong(list[0]) <= wrong(list[1]) ? 0 : 1, alone = !single && wrong(list[1 - k]) > 0.6;
        const against = list.reduce((s, r) => s + badLength(r), 0); // anche quella della direzione scartata
        if (alone) { list = [list[k]]; ends = [ends[k]]; }
        detours(ways, ends, list);
        const used = new Set(list.flatMap((r) => r.runs.map((x) => x.id)));
        const cost = ways.reduce((s, w) => s + (used.has(w.id) ? 0 : lengthOf(w.xy)), 0) + against;
        if (!best || cost < best.cost - 0.05 * whole) best = { list, alone, cost };
      }
      if (!best) refuse("Il percorso non collega i due capolinea.");
      const { list, alone } = best;
      if (alone && !ways.every((w) => w.dir || w.closed)) warnings.push({ code: "one_way", text: "Le strade della relazione valgono quasi tutte per una direzione sola: l'altra manca e va creata a mano." });
      trips = [];
      for (const [n, r] of list.entries()) trips.push({ runs: await repair(r.runs, ctx, warnings, list.length === 1 ? "Percorso" : n ? "Ritorno" : "Andata") });
      if (trips.some((t) => !t.runs.length)) refuse("Il percorso è vietato quasi per intero in una direzione.");
      const used = new Set(trips.flatMap((t) => t.runs.map((r) => r.id)));
      const lost = ways.filter((w) => !used.has(w.id));
      if (lost.length) warnings.push({ code: "unused", at: lost[0].xy[0], places: lost.map((w) => w.xy[w.xy.length >> 1]), ways: lost.map((w) => w.id),
        text: `${lost.length === 1 ? "Una strada della relazione non è finita" : `${lost.length} strade della relazione non sono finite`} in nessuna direzione, per circa ${round(lost.reduce((s, w) => s + lengthOf(w.xy), 0))}: controlla se il percorso ci passa.` });
    }

    if (trips.length === 2 && masters.length > 1) refuse("La relazione è in più di una route_master: va sistemato prima a mano.");

    // Way usate solo in parte: in PTv2 andrebbero divise.
    const partial = new Map();
    for (const t of trips) t.runs.forEach((r, i) => {
      const n = r.w.nodes.length - 1;
      if (r.w.closed || !i || i === t.runs.length - 1) return; // i capolinea a metà way sono normali
      if (Math.min(r.i, r.j) > 0 || Math.max(r.i, r.j) < n) partial.set(r.id, points(r)[0]);
    });
    if (partial.size) warnings.push({ code: "split", at: [...partial.values()][0], places: [...partial.values()], ways: [...partial.keys()],
      text: `${partial.size === 1 ? "Una way è usata" : `${partial.size} way sono usate`} solo in parte: ${partial.size === 1 ? "va divisa" : "vanno divise"} all'incrocio.` });

    assign(p, trips, warnings);
    if (!p.stops.length) warnings.push({ code: "no_stops", text: "La relazione non ha fermate: vanno aggiunte." });
    if (p.corrected) ctx.corrected = p.corrected;
    // Senza ruoli l'andata è quella nell'ordine dei membri.
    if (!roles && trips.length === 2) {
      const pos = (x) => p.path.findIndex((w) => w.id === x.id), l = trips[0].runs;
      if (pos(l[0]) > pos(l[l.length - 1])) trips.reverse();
    }
    label(trips, tags, circular, !roles);
    return { trips, circular, roles, warnings, corrected: p.corrected, repaired: ctx.repaired, stops: p.stops, master: masters[0] || null, osc: osc(relation, trips, masters[0], circular) };
  }

  // Nomi e capolinea delle direzioni, presi dai tag e dalle fermate di OSM.
  function label(trips, tags, circular, sorted) {
    const ends = (t) => { const l = t.stops.map(stopName).filter(Boolean); return [l[0] || "", l[l.length - 1] || ""]; };
    const [first, last] = ends(trips[0]);
    let from = tags.from || first, to = tags.to || last;
    if (trips.length === 2 && tags.from && tags.to && !sorted) {
      if (sameName(tags.from, tags.to)) [from, to] = [first || tags.from, last || tags.to];
      else if ((sameName(tags.from, last) && !sameName(tags.from, first)) || (sameName(tags.to, first) && !sameName(tags.to, last))) trips.reverse(); // la prima è quella dei tag
    }
    trips[0].from = from; trips[0].to = to;
    if (trips[1]) { trips[1].from = to; trips[1].to = from; }
    for (const t of trips) {
      const head = `${MODE[tags.route] || tags.route}${tags.ref ? " " + tags.ref : ""}`;
      t.name = trips.length === 1 && tags.name ? tags.name : t.from && t.to ? `${head}: ${t.from} => ${t.to}` : tags.name || head;
    }
    if (circular) trips[0].roundtrip = true;
  }

  // Ruoli ammessi in PTv2.
  function role(s) {
    const suffix = /entry/.test(s.m.role) ? "_entry_only" : /exit/.test(s.m.role) ? "_exit_only" : "";
    return (s.platform ? "platform" : "stop") + suffix;
  }

  const xml = (v) => String(v).replace(/[&<>"'\n\t]/g, (c) => `&#${c.charCodeAt(0)};`);
  function relationXML(id, version, members, tags) {
    return `    <relation id="${id}"${version ? ` version="${version}"` : ""}>\n${members.map((m) => `      <member type="${m.type}" ref="${m.ref}" role="${xml(m.role)}"/>\n`).join("")}${
      Object.entries(tags).filter(([, v]) => v).map(([k, v]) => `      <tag k="${xml(k)}" v="${xml(v)}"/>\n`).join("")}    </relation>\n`;
  }

  const MASTER_TAGS = ["ref", "operator", "operator:wikidata", "network", "network:wikidata", "colour", "website", "wikidata", "wikipedia", "gtfs:route_id", "gtfs:feed", "ref:gtfs"];
  // La relazione di partenza resta, con la sua storia, come prima direzione.
  function osc(relation, trips, master, circular) {
    const base = { ...relation.tags };
    for (const k of ["distance", "gtfs:trip_id", "gtfs:shape_id", "gtfs:trip_id:sample"]) if (trips.length === 2) delete base[k];
    const body = trips.map((t, n) => {
      const members = t.stops.map((s) => ({ type: s.m.type, ref: s.m.ref, role: role(s) }));
      let last = null;
      for (const r of t.runs) { if (r.id !== last || r.gap) members.push({ type: "way", ref: r.id, role: "" }); last = r.id; }
      const tags = { ...base, "public_transport:version": "2", name: t.name, from: t.from, to: t.to };
      if (circular) tags.roundtrip = "yes"; else if (trips.length === 2) delete tags.roundtrip;
      if (n && base.via) tags.via = base.via.split(";").map((v) => v.trim()).reverse().join(";");
      return { members, tags };
    });
    let create = "", modify = relationXML(relation.id, relation.version, body[0].members, body[0].tags), later = "";
    if (body[1]) {
      create = relationXML(-1, 0, body[1].members, body[1].tags);
      const add = { type: "relation", ref: -1, role: "" };
      if (master) modify += relationXML(master.id, master.version, master.members.flatMap((m) => (m.type === "relation" && m.ref === relation.id ? [m, add] : [m])), master.tags);
      else {
        const tags = { type: "route_master", route_master: relation.tags.route, name: relation.tags.name || `${MODE[relation.tags.route] || relation.tags.route} ${relation.tags.ref || ""}`.trim() };
        for (const k of MASTER_TAGS) if (relation.tags[k]) tags[k] = relation.tags[k];
        later = relationXML(-2, 0, [{ type: "relation", ref: relation.id, role: "" }, add], tags);
      }
    }
    const block = (name, text) => (text ? `  <${name}>\n${text}  </${name}>\n` : "");
    return `<?xml version="1.0" encoding="UTF-8"?>\n<osmChange version="0.6" generator="transit.giope.re">\n${block("create", create)}${block("modify", modify)}${block("create", later)}</osmChange>\n`;
  }

  // ------------------------------------------------------------ dati da OSM
  const OSM = "https://api.openstreetmap.org/api/0.6";
  // Risposta JSON dell'API di OSM in mappe per id.
  function parse(doc) {
    const out = { nodes: new Map(), ways: new Map(), relations: new Map() };
    for (const x of doc.elements) {
      if (x.type === "node") out.nodes.set(x.id, { lon: x.lon, lat: x.lat, tags: x.tags });
      else if (x.type === "way") out.ways.set(x.id, { nodes: x.nodes || [], tags: x.tags });
      else out.relations.set(x.id, { id: x.id, version: x.version, tags: x.tags || {}, members: x.members || [] });
    }
    return out;
  }
  async function get(path) {
    const res = await fetch(OSM + path);
    if (!res.ok) throw new Error(`OpenStreetMap risponde ${res.status}`);
    return parse(await res.json());
  }
  // Scarica la relazione com'è adesso su OSM, con i membri e la route_master.
  async function load(id) {
    const [full, parents] = await Promise.all([get(`/relation/${id}/full.json`), get(`/relation/${id}/relations.json`)]);
    const relation = full.relations.get(id), centres = new Map();
    for (const m of relation.members) {
      if (m.type !== "relation") continue;
      const f = await get(`/relation/${m.ref}/full.json`), pts = [...f.nodes.values()];
      if (pts.length) centres.set(m.ref, [pts.reduce((s, q) => s + q.lon, 0) / pts.length, pts.reduce((s, q) => s + q.lat, 0) / pts.length]);
    }
    return { data: { relation, ways: full.ways, nodes: full.nodes, centres }, masters: [...parents.relations.values()].filter((r) => r.tags.type === "route_master") };
  }
  const fetchRoads = (b) => get(`/map.json?bbox=${b.map((v) => v.toFixed(6)).join(",")}`);

  root.PTV2 = { Refusal, convert, load, fetchRoads, parse, oneway, sameName, stopName,
    kit: { STOP_ROLE, ROAD, isStop, metres, toSegment, lengthOf, inOrder, points, relationXML } }; // per fix.js
})(typeof window === "undefined" ? module.exports : window);
