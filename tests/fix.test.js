// node --test tests/*.test.js
const test = require("node:test");
const assert = require("node:assert");
const { FIX } = require("../web/fix.js");
const { PTV2 } = require("../web/convert.js");

/* La linea va da ovest (0) a est (5); il nodo n è a n × 100 metri circa. I nodi da 100 in su stanno più a nord. */
const at = (n) => ({ lon: 12.4 + (n % 100) * 0.0012, lat: 41.9 + Math.floor(n / 100) * 0.0009 });
const ROADS = [[10, [0, 1]], [11, [2, 1]], [12, [2, 3]], [13, [3, 4]], [14, [4, 5]]];
const STOPS = [[901, 0.1, "Ovest"], [902, 1.5, "Museo"], [903, 2.5, "Centro"], [904, 3.5, "Scuola"], [905, 4.9, "Est"]];

function town(order, stops = STOPS.map(([id]) => id), { tags = {}, role = "platform", roads = ROADS } = {}) {
  const ways = new Map(), nodes = new Map();
  for (const [id, list, t] of roads) { ways.set(id, { nodes: list, tags: { highway: "residential", ...t } }); for (const n of list) nodes.set(n, at(n)); }
  for (const [id, x, name] of STOPS) nodes.set(id, { lon: at(0).lon + x * 0.0012, lat: 41.89995, tags: { highway: "bus_stop", name } });
  return { relation: { id: 1, version: 3, tags: { type: "route", route: "bus", "public_transport:version": "2", from: "Ovest", to: "Est", ...tags },
    members: [...stops.map((ref) => ({ type: "node", ref, role })), ...order.map((w) => (Array.isArray(w) ? { type: "way", ref: w[0], role: w[1] } : { type: "way", ref: w, role: "" }))] }, ways, nodes, centres: new Map() };
}
const ways = (r) => r.members.filter((m) => m.type === "way").map((m) => m.ref);
const stops = (r) => r.members.filter((m) => m.type === "node").map((m) => m.ref);
const GOOD = [10, 11, 12, 13, 14], ALL = [901, 902, 903, 904, 905];

test("una relazione a posto non si tocca", () => {
  const r = FIX.fix(town(GOOD));
  assert.deepEqual([r.changes, r.left], [[], []]);
});

test("way in disordine: tornano in fila, nel verso delle fermate", () => {
  for (const order of [[12, 10, 14, 11, 13], [14, 12, 13, 11, 10]]) {
    const r = FIX.fix(town(order));
    assert.deepEqual(ways(r), GOOD);
    assert.deepEqual(stops(r), ALL);
    assert.equal(r.changes.length, 1);
    assert.match(r.osc, /<modify>\s*<relation id="1" version="3">/);
  }
});

test("way in disordine con un pezzo che manca: ogni pezzo in fila", () => {
  const r = FIX.fix(town([14, 11, 13, 10]));
  assert.deepEqual(ways(r), [10, 11, 13, 14]);
});

test("una diramazione non si ordina da sola", () => {
  const r = FIX.fix(town([12, 10, 14, 11, 13, 15], undefined, { roads: [...ROADS, [15, [2, 102]]] }));
  assert.deepEqual(r.changes, []);
  assert.equal(r.left.length, 1);
});

test("una rotatoria intera resta fra le sue strade", () => {
  const roads = [[10, [0, 1]], [20, [1, 101, 102, 2, 1], { junction: "roundabout" }], [21, [2, 5]]];
  const r = FIX.fix(town([21, 10, 20], undefined, { roads }));
  assert.deepEqual(ways(r), [10, 20, 21]);
});

test("percorso al contrario: si gira, ma non contromano", () => {
  assert.deepEqual(ways(FIX.fix(town(GOOD.slice().reverse()))), GOOD);
  const roads = [[10, [0, 1]], [11, [2, 1], { oneway: "yes" }], ...ROADS.slice(2)];
  const r = FIX.fix(town(GOOD.slice().reverse(), undefined, { roads }));
  assert.deepEqual(r.changes, []);
  assert.equal(r.left.length, 1);
});

test("fermate fuori posto: si spostano solo quelle", () => {
  const r = FIX.fix(town(GOOD, [901, 904, 902, 903, 905]));
  assert.deepEqual(stops(r), ALL);
  assert.match(r.changes[0], /^1 fermata/);
});

test("strada percorsa avanti e indietro: elencata due volte", () => {
  const roads = [...ROADS, [15, [2, 102]]];
  assert.deepEqual(ways(FIX.fix(town([10, 11, 15, 12, 13, 14], undefined, { roads }))), [10, 11, 15, 15, 12, 13, 14]);
});

test("ruoli, colore, partenza e arrivo", () => {
  const r = FIX.fix(town([[10, "forward"], ...GOOD.slice(1)], ALL, { role: "stop 1", tags: { colour: "FFCC00", from: "Est", to: "Ovest", name: "Bus 5: Est => Ovest" } }));
  assert.ok(r.members.every((m) => m.role === (m.type === "node" ? "platform" : "")));
  assert.deepEqual([r.tags.colour, r.tags.from, r.tags.to, r.tags.name], ["#FFCC00", "Ovest", "Est", "Bus 5: Ovest => Est"]);
  assert.equal(r.changes.length, 4);
  const empty = FIX.fix(town(GOOD, ALL, { tags: { from: "", to: "" } }));
  assert.deepEqual([empty.tags.from, empty.tags.to], ["Ovest", "Est"]);
});

test("andata e ritorno insieme: va convertita, non corretta", () => {
  assert.throws(() => FIX.fix(town([[10, "forward"], 11], ALL, { tags: { "public_transport:version": "1" } })), PTV2.Refusal);
});
