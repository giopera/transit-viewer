/* Correzioni semplici di una relazione già divisa per direzione: way in disordine, percorso
   al contrario, fermate fuori posto, ruoli sbagliati, colore senza «#», partenza e arrivo.
   Come convert.js lavora nel browser, solo con dati OSM, e dà un file .osc da controllare.
   Ogni correzione resta solo se il risultato è davvero migliore: nel dubbio non si tocca. */
(function (root) {
  "use strict";

  const C = root.PTV2 || require("./convert.js").PTV2;
  const { STOP_ROLE, ROAD, isStop, metres, toSegment, inOrder, points, relationXML } = C.kit;

  // I problemi segnalati dal sito per cui vale la pena provare.
  const CODES = ["unsorted", "path_reversed", "spur", "stop_order", "bad_role", "direction_roles", "bad_colour", "from_to_swapped", "no_from_to"];
  const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;
  const first = (w) => w.nodes[0], last = (w) => w.nodes[w.nodes.length - 1];

  function read({ relation, ways, nodes, centres }) {
    const mode = relation.tags.route, path = [], stops = [], slots = [];
    for (const m of relation.members) {
      const role = m.role || "", w = m.type === "way" ? ways.get(m.ref) : null;
      const area = w && [w.tags?.public_transport, w.tags?.highway, w.tags?.railway].includes("platform");
      if (m.type === "way" && !area && !STOP_ROLE.test(role)) {
        if (!w || w.nodes.length < 2 || w.nodes.some((n) => !nodes.has(n))) throw new C.Refusal("Mancano alcune way della relazione.");
        path.push({ id: m.ref, m, nodes: w.nodes, dir: C.oneway(w.tags, mode), closed: first(w) === last(w), xy: w.nodes.map((n) => [nodes.get(n).lon, nodes.get(n).lat]) });
        slots.push("way");
        continue;
      }
      const tags = (m.type === "node" ? nodes.get(m.ref)?.tags : w?.tags) || {};
      let at = centres?.get(m.ref);
      if (m.type === "node" && nodes.has(m.ref)) at = [nodes.get(m.ref).lon, nodes.get(m.ref).lat];
      if (w) {
        const l = w.nodes.map((n) => nodes.get(n)).filter(Boolean);
        at = l.length ? [l.reduce((s, p) => s + p.lon, 0) / l.length, l.reduce((s, p) => s + p.lat, 0) / l.length] : null;
      }
      if (!at || (!STOP_ROLE.test(role) && !isStop(tags))) { slots.push(m); continue; } // altri membri: non si toccano
      const platform = m.type !== "node" || (tags.public_transport ? tags.public_transport === "platform" : /platform/.test(role) || tags.highway === "bus_stop");
      stops.push({ m, tags, at, platform });
      slots.push("stop");
    }
    return { mode, road: ROAD.includes(mode), path, stops, slots };
  }

  // ------------------------------------------------------------ way in ordine
  // Pezzi del percorso che non si toccano fra loro.
  function parts(path) {
    const group = path.map((_, i) => i), at = new Map();
    const find = (i) => { while (group[i] !== i) i = group[i] = group[group[i]]; return i; };
    path.forEach((w, i) => w.nodes.forEach((n) => { if (at.has(n)) group[find(i)] = find(at.get(n)); else at.set(n, i); }));
    const out = new Map();
    path.forEach((w, i) => { const g = find(i); if (!out.has(g)) out.set(g, []); out.get(g).push(w); });
    return [...out.values()];
  }

  // Interruzioni nell'elenco, contate come farebbe chi lo segue way per way.
  function breaks(path) {
    let exits = null, n = 0;
    for (const w of path) {
      const ends = w.closed ? w.nodes : [first(w), last(w)];
      const hit = exits && ends.filter((x) => exits.includes(x));
      if (exits && !hit.length) n++;
      exits = w.closed || !hit?.length ? ends : hit.length === 2 ? ends : [hit[0] === first(w) ? last(w) : first(w)];
    }
    return n;
  }

  /* Un percorso che usa ogni way elencata una volta sola. legal: rispetta i sensi unici.
     A ogni incrocio si prova prima la way più vicina nell'elenco. Le way chiuse
     (rotatorie) si attraversano: contano come un punto solo. */
  function trail(path, start, legal) {
    const hub = new Map();
    for (const w of path) if (w.closed) for (const n of w.nodes) hub.set(n, hub.get(n) ?? `h${w.id}`);
    const key = (n) => hub.get(n) ?? n, open = path.map((w, i) => ({ w, i })).filter(({ w }) => !w.closed), out = new Map();
    const add = (n, x) => { if (!out.has(n)) out.set(n, []); out.get(n).push(x); };
    for (const { w, i } of open) {
      if (!legal || w.dir >= 0) add(key(first(w)), { w, i, d: 1, to: key(last(w)) });
      if (!legal || w.dir <= 0) add(key(last(w)), { w, i, d: -1, to: key(first(w)) });
    }
    const used = new Set(), walk = [], stack = [];
    let work = 0;
    const choices = (node, prev) => (out.get(node) || []).filter((x) => !used.has(x.i)).sort((a, b) => Math.abs(a.i - prev - 1) - Math.abs(b.i - prev - 1));
    stack.push(choices(key(start), -1));
    while (stack.length) { // senza ricorsione: ci sono relazioni con migliaia di way
      if (walk.length === open.length) return withHubs(path, walk);
      if (++work > 30000) return null;
      const x = stack[stack.length - 1].shift();
      if (!x) { stack.pop(); const back = walk.pop(); if (back) used.delete(back.i); continue; }
      used.add(x.i); walk.push(x);
      stack.push(choices(x.to, x.i));
    }
    return null;
  }
  // Rimette le rotatorie intere fra le way che le usano.
  function withHubs(path, walk) {
    const rings = path.filter((w) => w.closed), left = new Set(rings), out = [];
    for (const [k, x] of walk.entries()) {
      const enter = x.d > 0 ? first(x.w) : last(x.w), prev = walk[k - 1], leave = prev && (prev.d > 0 ? last(prev.w) : first(prev.w));
      if (enter !== leave || !prev) for (const r of rings) if (left.has(r) && r.nodes.includes(enter) && (!prev || r.nodes.includes(leave))) { out.push(r); left.delete(r); break; }
      out.push(x.w);
    }
    const end = walk[walk.length - 1];
    if (end) for (const r of rings) if (left.has(r) && r.nodes.includes(end.d > 0 ? last(end.w) : first(end.w))) { out.push(r); left.delete(r); }
    return left.size ? null : out;
  }

  // Linee del percorso, nel verso in cui si leggono le way. Una linea nuova a ogni interruzione.
  function lines(path) {
    const out = [];
    let block = [];
    const flush = () => {
      if (!block.length) return;
      const b = orient(block), runs = inOrder(b);
      if (runs) out.push(runs.map(points).reduce((l, p) => l.concat(l.length ? p.slice(1) : p), []));
      else b.forEach((w) => out.push(w.xy));
      block = [];
    };
    for (const w of path) {
      if (block.length && breaks([...block.slice(-2), w]) > breaks(block.slice(-2))) flush();
      block.push(w);
    }
    flush();
    return out;
  }
  // inOrder vuole sapere il verso della prima way; i sensi unici qui non contano.
  function orient(block) {
    const [a, b] = block, w = { ...a, dir: a.dir || 1 };
    if (!a.closed && b) {
      const ends = b.closed ? b.nodes : [first(b), last(b)], fwd = ends.includes(last(a)), back = ends.includes(first(a));
      if (fwd !== back) w.dir = fwd ? 1 : -1;
    }
    return [w, ...block.slice(1).map((x) => (x.closed ? x : { ...x, dir: 0 }))];
  }
  // Way percorse contromano.
  function against(path) {
    const runs = inOrder(orient(path));
    return runs ? runs.filter((r, k) => !r.w.closed && path[k].dir && (r.j - r.i) * path[k].dir < 0).length : 0;
  }

  // ------------------------------------------------------------ fermate
  // Dove ogni fermata cade lungo la linea; più posizioni se la linea ci ripassa.
  function places(stops, line, limit) {
    const along = [0];
    for (let i = 1; i < line.length; i++) along.push(along[i - 1] + metres(line[i - 1], line[i]));
    return stops.map((s) => {
      const hits = [];
      let best = Infinity;
      for (let i = 1; i < line.length; i++) {
        const h = toSegment(s.at, line[i - 1], line[i]);
        hits.push({ dist: h.dist, side: h.side, pos: along[i - 1] + h.t * (along[i] - along[i - 1]) });
        best = Math.min(best, h.dist);
      }
      return best > limit ? null : hits.filter((h) => h.dist <= Math.max(best + 30, 40));
    });
  }
  // Fermate che si incontrano solo prima di quella che le precede (stessa regola del sito).
  function misplaced(at) {
    const wrong = [];
    let now = 0;
    at.forEach((hits, i) => {
      if (!hits) return;
      const next = Math.min(...hits.filter((h) => h.pos >= now - 60).map((h) => h.pos));
      if (next === Infinity) wrong.push(i); else now = Math.max(now, next);
    });
    return wrong;
  }
  const disorder = (stops, line, limit) => misplaced(places(stops, line, limit)).length;

  // Rimette in ordine solo le fermate fuori posto: la fila giusta più lunga resta com'è.
  function sortStops(stops, line, limit) {
    const at = places(stops, line, limit);
    if (!misplaced(at).length) return null;
    // Una posizione per fermata: la più vicina, meglio con la palina a destra.
    const pos = at.map((hits) => hits && hits.slice().sort((a, b) => (a.dist + (a.side === 1 ? 0 : 6)) - (b.dist + (b.side === 1 ? 0 : 6)))[0].pos);
    const known = pos.map((p, i) => i).filter((i) => pos[i] !== null), len = new Map(), from = new Map();
    let end = null;
    for (const i of known) {
      len.set(i, 1);
      for (const j of known) { if (j >= i) break; if (pos[j] <= pos[i] + 20 && len.get(j) + 1 > len.get(i)) { len.set(i, len.get(j) + 1); from.set(i, j); } }
      if (end === null || len.get(i) > len.get(end)) end = i;
    }
    const keep = new Set();
    for (let i = end; i !== undefined && i !== null; i = from.get(i)) keep.add(i);
    const out = stops.map((_, i) => i).filter((i) => keep.has(i) || pos[i] === null);
    for (const i of known) {
      if (keep.has(i)) continue;
      const k = out.findIndex((j) => pos[j] !== null && pos[j] > pos[i]);
      out.splice(k < 0 ? out.length : k, 0, i);
    }
    const sorted = out.map((i) => stops[i]);
    return disorder(sorted, line, limit) < misplaced(at).length ? { stops: sorted, moved: known.length - keep.size } : null;
  }

  // La posizione sulla strada e la sua banchina si spostano insieme; se la relazione elenca
  // prima tutte le une e poi tutte le altre, sono due file separate.
  function stopLists(stops) {
    const road = stops.filter((s) => !s.platform), poles = stops.filter((s) => s.platform);
    if (road.length > 1 && poles.length > 1) {
      const i = (s) => stops.indexOf(s);
      if (i(road[road.length - 1]) < i(poles[0]) || i(poles[poles.length - 1]) < i(road[0])) return i(road[0]) ? [poles, road] : [road, poles];
    }
    return [stops];
  }
  function units(list) {
    const out = [];
    for (const s of list) {
      const u = out[out.length - 1], p = u?.all[u.all.length - 1];
      if (u?.all.length === 1 && p.platform !== s.platform && metres(p.at, s.at) < 50) { u.all.push(s); if (s.platform) u.at = s.at; } else out.push({ at: s.at, all: [s] });
    }
    return out;
  }

  // ------------------------------------------------------------ ruoli e tag
  function stopRole(s) {
    const suffix = /entry/.test(s.m.role) ? "_entry_only" : /exit/.test(s.m.role) ? "_exit_only" : "";
    return (s.platform ? "platform" : "stop") + suffix;
  }
  const GOOD = /^(stop|platform)(_entry_only|_exit_only)?$/;

  /* data come per la conversione. Dà { changes: [testo], codes: [problemi corretti], left: [testo], lines, stops, osc } oppure, se non
     c'è niente da correggere, changes vuoto. */
  function fix(data) {
    const { relation } = data, p = read(data), tags = { ...relation.tags }, changes = [], codes = [], left = [];
    const v2 = tags["public_transport:version"] === "2";
    const roled = p.path.filter((w) => ["forward", "backward"].includes(w.m.role));
    if (roled.length && !v2) throw new C.Refusal("Andata e ritorno sono nella stessa relazione: va convertita in PTv2, non riordinata.");
    const limit = p.road ? 60 : 250;
    let { path, stops } = p;

    // Percorso.
    const spurs = breaks(path) ? doubled(path) : null;
    if (spurs) {
      changes.push(plural(spurs.length - path.length, "strada percorsa avanti e indietro ora è elencata due volte", "strade percorse avanti e indietro ora sono elencate due volte"));
      codes.push("spur");
      path = spurs;
    }
    const groups = parts(path), before = breaks(path);
    if (path.length && before > groups.length - 1) {
      const sorted = arrange(groups, stops, limit, path);
      if (sorted && breaks(sorted) < before) {
        const moved = sorted.filter((w, i) => w !== path[i]).length;
        path = sorted;
        codes.push("unsorted");
        changes.push(`Strade rimesse in fila (${plural(moved, "membro spostato", "membri spostati")})`);
      } else left.push("Le strade non formano un percorso unico: vanno ordinate a mano.");
    } else if (groups.length === 1) {
      const line = lines(path);
      if (line.length === 1 && p.mode !== "ferry") {
        const wrong = disorder(stops, line[0], limit), back = path.slice().reverse();
        if (wrong > 2 && disorder(stops, line[0].slice().reverse(), limit) < wrong / 2) {
          if (against(back) <= against(path)) { path = back; codes.push("path_reversed"); changes.push("Percorso girato: ora segue le fermate, dalla partenza all'arrivo"); }
          else left.push("Il percorso sembra al contrario, ma girandolo si andrebbe contromano.");
        }
      }
    }

    // Fermate: solo lungo un percorso unico, che si legge in un verso.
    const drawn = lines(path);
    if (drawn.length === 1 && p.mode !== "ferry" && breaks(path) === 0) {
      let moved = 0;
      const lists = stopLists(stops).map((l) => {
        const r = sortStops(units(l), drawn[0], limit);
        if (r) moved += r.moved;
        return r ? r.stops.flatMap((u) => u.all) : l;
      });
      const next = lists.flat(), ends = (l) => { const n = l.filter((s) => C.stopName(s)); return n.length ? C.sameName(tags.from, C.stopName(n[0])) + C.sameName(tags.to, C.stopName(n[n.length - 1])) : 0; };
      // Se le fermate ai capi andavano d'accordo con from e to e poi non più, l'ordine giusto era un altro.
      if (moved && ends(next) >= ends(stops) && next.some((s, i) => s !== stops[i])) {
        stops = next;
        codes.push("stop_order");
        changes.push(plural(moved, "fermata rimessa al suo posto", "fermate rimesse al loro posto"));
      }
    }

    // Ruoli.
    let roles = 0;
    stops = stops.map((s) => { if (GOOD.test(s.m.role)) return s; roles++; return { ...s, m: { ...s.m, role: stopRole(s) } }; });
    if (roles) codes.push("bad_role");
    if (roles) changes.push(plural(roles, "ruolo di fermata corretto", "ruoli di fermata corretti"));
    if (roled.length) {
      codes.push("direction_roles");
      path = path.map((w) => (roled.some((x) => x.m === w.m) ? { ...w, m: { ...w.m, role: "" } } : w));
      changes.push(plural(roled.length, "ruolo forward o backward tolto", "ruoli forward o backward tolti"));
    }

    // Tag.
    if (/^([0-9a-f]{3}|[0-9a-f]{6})$/i.test(tags.colour || "")) {
      codes.push("bad_colour");
      tags.colour = `#${tags.colour}`;
      changes.push(`Colore: ${tags.colour}`);
    }
    const named = stops.filter((s) => C.stopName(s));
    const [a, b] = [named[0], named[named.length - 1]].map((s) => C.stopName(s)), whole = drawn.length === 1 && named.length > 1 && !left.length;
    if (whole && tags.from && tags.to && C.sameName(tags.from, b) && C.sameName(tags.to, a) && !C.sameName(tags.from, a) && !C.sameName(tags.to, b)) {
      const old = [tags.from, tags.to];
      [tags.to, tags.from] = old;
      codes.push("from_to_swapped");
      if (tags.name) tags.name = tags.name.replace(/^(.*?)(\S.*?)(\s*(?:=>|→|->)\s*)(.+)$/, (all, head, x, arrow, y) => (`${head}${x}`.endsWith(old[0]) && y === old[1] ? `${`${head}${x}`.slice(0, -old[0].length)}${old[1]}${arrow}${old[0]}` : all));
      changes.push(`Partenza e arrivo scambiati: ${tags.from} → ${tags.to}`);
    } else if (whole && (!tags.from || !tags.to) && C.stopName(stops[0]) && C.stopName(stops[stops.length - 1])) {
      tags.from ||= a; tags.to ||= b;
      codes.push("no_from_to");
      changes.push(`Partenza e arrivo dalle fermate: ${tags.from} → ${tags.to}`);
    }

    // Ogni membro torna in un posto del suo tipo, così le modifiche restano poche.
    const ways = path.map((w) => w.m), halts = stops.map((s) => s.m), members = [];
    let lastWay = p.slots.lastIndexOf("way");
    p.slots.forEach((slot, i) => {
      if (slot === "way") { members.push(ways.shift()); if (i === lastWay) members.push(...ways.splice(0)); }
      else members.push(slot === "stop" ? halts.shift() : slot);
    });
    const osc = `<?xml version="1.0" encoding="UTF-8"?>\n<osmChange version="0.6" generator="transit.giope.re">\n  <modify>\n${relationXML(relation.id, relation.version, members, tags)}  </modify>\n</osmChange>\n`;
    return { changes, codes, left, lines: drawn, stops, members, tags, osc };
  }

  // Le way in fila, pezzo per pezzo. Fra i percorsi possibili si sceglie quello che segue
  // i sensi unici, poi le fermate, poi l'ordine di prima.
  function arrange(groups, stops, limit, original) {
    const index = new Map(original.map((w, i) => [w, i])), done = [];
    for (const g of groups) {
      const degree = new Map(), hub = new Map();
      for (const w of g) if (w.closed) for (const n of w.nodes) hub.set(n, hub.get(n) ?? w.nodes[0]);
      const key = (n) => hub.get(n) ?? n;
      for (const w of g) if (!w.closed) for (const n of [first(w), last(w)]) degree.set(key(n), (degree.get(key(n)) || 0) + 1);
      const odd = [...degree].filter(([, d]) => d % 2).map(([n]) => n);
      if (odd.length > 2) return null; // rami: non è un percorso solo
      const open = g.filter((w) => !w.closed);
      if (!open.length) { done.push(g); continue; }
      const starts = odd.length ? odd : [...new Set([first(open[0]), last(open[0]), ...open.slice(0, 1).flatMap((w) => w.nodes.slice(0, 1))])];
      let best = null;
      for (const legal of [true, false]) {
        for (const s of starts) {
          const t = trail(g, s, legal);
          if (!t || breaks(t)) continue;
          const l = lines(t);
          const cost = [against(t), l.length === 1 ? disorder(stops, l[0], limit) : stops.length, t.reduce((n, w, i) => n + (i && index.get(w) < index.get(t[i - 1]) ? 1 : 0), 0)];
          if (!best || cost[0] < best.cost[0] || (cost[0] === best.cost[0] && (cost[1] < best.cost[1] || (cost[1] === best.cost[1] && cost[2] < best.cost[2])))) best = { t, cost };
        }
        if (best) break;
      }
      if (!best) return null;
      done.push(best.t);
    }
    // I pezzi separati nell'ordine delle fermate che servono, o in quello di prima.
    const rank = (t) => {
      const near = stops.map((s, i) => ({ i, d: Math.min(...t.map((w) => Math.min(...w.xy.slice(1).map((q, k) => toSegment(s.at, w.xy[k], q).dist)))) })).filter((x) => x.d < limit).map((x) => x.i);
      return near.length ? near.reduce((a, b) => a + b, 0) / near.length : null;
    };
    if (done.length > 1) {
      const ranks = done.map(rank), mean = (t) => t.reduce((s, w) => s + index.get(w), 0) / t.length;
      const order = done.map((t, i) => ({ t, r: ranks.includes(null) ? mean(t) : ranks[i] })).sort((a, b) => a.r - b.r);
      return order.flatMap((x) => x.t);
    }
    return done[0];
  }

  // Le way in cui il mezzo torna indietro sono elencate una volta: servono due volte.
  function doubled(path) {
    const out = [];
    let entry = null, exit = null, n = 0;
    for (const w of path) {
      const ends = w.closed ? w.nodes : [first(w), last(w)], p = out[out.length - 1];
      if (p && !p.closed && exit !== null && entry !== null && !ends.includes(exit) && ends.includes(entry)) {
        if (p.dir) return null; // a senso unico non si torna indietro
        out.push(p); n++;
        [entry, exit] = [exit, entry];
      }
      const from = exit !== null && ends.includes(exit) ? exit : null;
      out.push(w);
      if (w.closed) { entry = exit = null; continue; }
      if (from === null) { // prima way, o dopo una rotatoria: l'uscita la dice la way seguente
        const next = path[path.indexOf(w) + 1], q = next && (next.closed ? next.nodes : [first(next), last(next)]);
        const prev = p && (p.closed ? p.nodes : []);
        if (prev?.includes(ends[0]) !== prev?.includes(ends[1])) [entry, exit] = prev.includes(ends[0]) ? ends : [ends[1], ends[0]];
        else if (q && q.includes(ends[0]) !== q.includes(ends[1])) [entry, exit] = q.includes(ends[1]) ? ends : [ends[1], ends[0]];
        else entry = exit = null;
      } else { entry = from; exit = ends[0] === from ? ends[1] : ends[0]; }
    }
    return n && !breaks(out) ? out : null;
  }

  root.FIX = { CODES, fix };
})(typeof window === "undefined" ? module.exports : window);
