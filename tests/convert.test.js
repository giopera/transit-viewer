// node --test tests/
const test = require("node:test");
const assert = require("node:assert");
const { PTV2 } = require("../web/convert.js");

/* Una griglia: il nodo N(x, y), x verso est e y verso nord, è a circa 100 metri dai vicini.
   La linea va da ovest (0) a est (5) sulla riga 0. */
const at = (n) => ({ lon: 12.4 + Math.floor(n / 100) * 0.0012, lat: 41.9 + (n % 100 - 50) * 0.0009 });
const N = (x, y = 0) => x * 100 + 50 + y;

function town(roads, members, stops = [], tags = {}) {
  const ways = new Map(), nodes = new Map();
  for (const [id, list, t] of roads) {
    ways.set(id, { nodes: list, tags: { highway: "residential", ...t } });
    for (const n of list) nodes.set(n, at(n));
  }
  // Paline a sud (-1) o a nord (1) della strada, circa 6 metri.
  for (const [id, x, side, name] of stops) nodes.set(id, { lon: at(N(0)).lon + x * 0.0012, lat: 41.9 + side * 0.00005, tags: { highway: "bus_stop", name } });
  return { relation: { id: 1, version: 7, tags: { type: "route", route: "bus", ref: "5", name: "Linea 5", ...tags },
    members: [...stops.map(([id]) => ({ type: "node", ref: id, role: "stop" })), ...members.map(([ref, role = ""]) => ({ type: "way", ref, role }))] }, ways, nodes, centres: new Map() };
}
const STOPS = [[9001, 0.2, -1, "Ovest"], [9002, 2.5, -1, "Centro"], [9003, 4.8, -1, "Est"], [9004, 4.8, 1, "Est"], [9005, 2.5, 1, "Centro"], [9006, 0.2, 1, "Ovest"]];
const ids = (t) => t.runs.map((r) => r.id);
const stops = (t) => t.stops.map((s) => s.m.ref);
const codes = (r) => r.warnings.map((w) => w.code);
const ROUNDABOUT = [N(2), N(2, -1), N(3, -1), N(3), N(3, 1), N(2, 1), N(2)];

test("una strada sola: due direzioni e una route_master", async () => {
  const r = await PTV2.convert(town([[10, [N(0), N(1), N(2)]], [11, [N(5), N(3), N(2)]]], [[10], [11]], STOPS, { from: "Ovest", to: "Est" }));
  assert.deepEqual(codes(r), []);
  assert.deepEqual(r.trips.map(ids), [[10, 11], [11, 10]]);
  assert.deepEqual(r.trips.map(stops), [[9001, 9002, 9003], [9004, 9005, 9006]]); // si guida a destra
  assert.equal(r.trips[1].name, "Bus 5: Est => Ovest");
  assert.match(r.osc, /<create>\s*<relation id="-1">[\s\S]*<modify>\s*<relation id="1" version="7">[\s\S]*<create>\s*<relation id="-2">/);
  assert.ok(!/forward|backward/.test(r.osc));
});

test("carreggiate separate con i ruoli", async () => {
  const roads = [[10, [N(0), N(1)]], [11, [N(1), N(2, -1), N(4)], { oneway: "yes" }], [12, [N(4), N(2, 2), N(1)], { oneway: "yes" }], [13, [N(4), N(5)]]];
  const r = await PTV2.convert(town(roads, [[10], [11, "forward"], [12, "forward"], [13]], [], { from: "Ovest", to: "Est" }));
  assert.deepEqual(r.trips.map(ids).sort(), [[10, 11, 13], [13, 12, 10]]);
  assert.deepEqual(codes(r), ["no_stops"]);
});

test("un ruolo contrario al senso unico segue la strada", async () => {
  const roads = [[10, [N(0), N(1)]], [11, [N(1), N(2, -1), N(4)], { oneway: "yes" }], [12, [N(4), N(2, 2), N(1)], { oneway: "yes" }], [13, [N(4), N(5)]]];
  const r = await PTV2.convert(town(roads, [[10], [11, "forward"], [12, "backward"], [13]], STOPS));
  assert.equal(r.corrected, 1);
  assert.equal(r.trips.length, 2);
  assert.ok(!codes(r).includes("gap"));
});

test("rotatoria intera: entra in tutte e due le direzioni", async () => {
  const roads = [[10, [N(0), N(2)]], [11, ROUNDABOUT, { junction: "roundabout" }], [12, [N(3), N(5)]]];
  const r = await PTV2.convert(town(roads, [[10], [11], [12]], STOPS, { from: "Ovest", to: "Est" }));
  assert.deepEqual(r.trips.map(ids), [[10, 11, 12], [12, 11, 10]]);
  assert.deepEqual(codes(r), []);
});

// La relazione ha solo l'arco sud della rotatoria: il ritorno deve usare quello nord.
const ARCS = [[10, [N(0), N(2)]], [11, [N(2), N(2, -1), N(3, -1), N(3)], { junction: "roundabout" }], [12, [N(3), N(5)]]];
const NORTH = [13, [N(3), N(3, 1), N(2, 1), N(2)], { highway: "residential", junction: "roundabout" }];
function near(...extra) {
  const all = town([...ARCS, ...extra], []);
  return async () => ({ ways: all.ways, nodes: all.nodes });
}

test("rotatoria spezzata: l'altra direzione prende l'arco giusto", async () => {
  const r = await PTV2.convert(town(ARCS, [[10], [11], [12]], STOPS, { from: "Ovest", to: "Est" }), { fetchRoads: near(NORTH) });
  assert.deepEqual(r.trips.map(ids), [[10, 11, 12], [12, 13, 10]]);
  assert.equal(r.repaired.length, 1);
  assert.deepEqual(r.repaired[0].added, [13]);
  assert.deepEqual(codes(r), []);
});

test("strade vietate ai bus: resta un buco, con l'avviso", async () => {
  const r = await PTV2.convert(town(ARCS, [[10], [11], [12]], STOPS, { from: "Ovest", to: "Est" }), { fetchRoads: near([13, NORTH[1], { access: "private" }]) });
  assert.deepEqual(codes(r), ["gap"]);
  assert.deepEqual(ids(r.trips[1]), [12, 10]);
  assert.match(r.osc, /<relation id="-1">/); // il file c'è lo stesso
});

test("tratto troppo lungo: non si cerca un'altra strada", async () => {
  let asked = 0;
  const roads = [[10, [N(0), N(2)]], [11, [N(2), N(12)], { oneway: "yes" }], [12, [N(12), N(24)]]];
  const r = await PTV2.convert(town(roads, [[10], [11], [12]]), { fetchRoads: async () => { asked++; return { ways: new Map(), nodes: new Map() }; } });
  assert.equal(asked, 0);
  assert.ok(codes(r).includes("gap"));
});

test("una direzione sola: una relazione, senza ruoli e in ordine", async () => {
  const roads = [[10, [N(0), N(1)]], [11, [N(2), N(1)]], [12, [N(2), N(5)]]];
  const r = await PTV2.convert(town(roads, [[12, "forward"], [10, "forward"], [11, "backward"]], STOPS.slice(0, 3)));
  assert.deepEqual(r.trips.map(ids), [[10, 11, 12]]);
  assert.ok(!r.osc.includes("<create>"));
  assert.match(r.osc, /k="name" v="Linea 5"/);
});

test("la route_master che c'è già prende la nuova direzione", async () => {
  const master = { id: 2, version: 3, tags: { type: "route_master", ref: "5" }, members: [{ type: "relation", ref: 9, role: "" }, { type: "relation", ref: 1, role: "" }] };
  const data = town([[10, [N(0), N(5)]]], [[10]], STOPS);
  const r = await PTV2.convert(data, { masters: [master] });
  assert.match(r.osc, /<relation id="2" version="3">\s*<member type="relation" ref="9" role=""\/>\s*<member type="relation" ref="1" role=""\/>\s*<member type="relation" ref="-1" role=""\/>/);
  assert.ok(!r.osc.includes('id="-2"'));
  await assert.rejects(PTV2.convert(data, { masters: [master, master] }), PTV2.Refusal);
});

test("i dati incompleti e i ruoli sconosciuti fermano la conversione", async () => {
  await assert.rejects(PTV2.convert(town([[10, [N(0), N(5)]]], [[10], [99]])), PTV2.Refusal);
  await assert.rejects(PTV2.convert(town([[10, [N(0), N(5)]]], [[10, "link"]])), PTV2.Refusal);
});

test("i tag con caratteri speciali restano validi nel file", async () => {
  const r = await PTV2.convert(town([[10, [N(0), N(5)]]], [[10]], STOPS, { operator: 'A & "B" <C>' }));
  assert.ok(r.osc.includes('v="A &#38; &#34;B&#34; &#60;C&#62;"'));
});

// Senza ruoli forward e backward: PTv1 lo dice solo il tag.
const THREE = [[10, [N(0), N(1)]], [11, [N(2), N(1)]], [12, [N(2), N(5)]]];
const siblings = { id: 2, version: 3, tags: { type: "route_master" }, members: [{ type: "relation", ref: 1, role: "" }, { type: "relation", ref: 9, role: "" }] };

test("senza ruoli e con le fermate di un lato: resta una direzione sola", async () => {
  const r = await PTV2.convert(town(THREE, [[10], [11], [12]], STOPS.slice(0, 3), { from: "Ovest", to: "Est", "public_transport:version": "1" }), { masters: [siblings, siblings] });
  assert.equal(r.roles, false);
  assert.deepEqual(r.trips.map(ids), [[10, 11, 12]]);
  assert.deepEqual(r.trips.map(stops), [[9001, 9002, 9003]]);
  assert.deepEqual(codes(r), []);
  assert.ok(!/<create>|id="2"/.test(r.osc)); // la route_master non cambia
  assert.match(r.osc, /k="public_transport:version" v="2"/);
});

test("senza ruoli si possono chiedere tutte e due le direzioni", async () => {
  const data = town(THREE, [[10], [11], [12]], STOPS.slice(0, 3), { from: "Ovest", to: "Est" });
  const r = await PTV2.convert(data, { single: false });
  assert.deepEqual(r.trips.map(ids), [[10, 11, 12], [12, 11, 10]]);
});

test("senza ruoli, andata e ritorno sulla stessa strada: conta l'ordine dei membri", async () => {
  const r = await PTV2.convert(town([[10, [N(0), N(2)]], [11, [N(2), N(2, 3)]], [12, [N(2), N(5)]]], [[10], [11], [11], [12]], STOPS.slice(0, 3)));
  assert.deepEqual(r.trips.map(ids), [[10, 11, 11, 12]]);
});

test("senza ruoli, una strada sola: il verso lo danno le fermate", async () => {
  const r = await PTV2.convert(town([[10, [N(5), N(0)]]], [[10]], STOPS.slice(0, 3)));
  assert.deepEqual(r.trips.map(stops), [[9001, 9002, 9003]]);
});

test("senza ruoli, un anello con le fermate ai due lati resta un percorso solo", async () => {
  const roads = [[10, [N(0), N(5)]], [11, [N(5), N(5, 1)]], [12, [N(5, 1), N(0, 1)]], [13, [N(0, 1), N(0)]]];
  const r = await PTV2.convert(town(roads, [[10], [11], [12], [13]], STOPS));
  assert.deepEqual(r.trips.map(ids), [[10, 11, 12, 13]]);
  assert.equal(r.circular, true);
});

test("senza ruoli l'andata è nell'ordine dei membri, anche con nomi ambigui", async () => {
  const list = [[9001, 0.2, -1, "Via Est"], [9002, 2.5, -1, "Centro"], [9003, 4.8, -1, "Via Ovest"]];
  const r = await PTV2.convert(town(THREE, [[10], [11], [12]], list, { from: "Ovest", to: "Est" }), { single: false });
  assert.deepEqual(ids(r.trips[0]), [10, 11, 12]);
  assert.deepEqual([r.trips[0].from, r.trips[0].to], ["Ovest", "Est"]);
});
