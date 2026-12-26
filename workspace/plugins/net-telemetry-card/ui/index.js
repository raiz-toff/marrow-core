const starterNode = { kind: "stack", gap: 4, children: [{ kind: "badge", label: "Starter Ready", tone: "ok" }, { kind: "mono", text: "marrow.ui.sdk/v1" }] };
const handleRpc = (target, msg) => {
  if (!msg || typeof msg !== "object" || msg.jsonrpc !== "2.0" || msg.id === undefined) return;
  if (msg.method === "slot.render") target.postMessage({ jsonrpc: "2.0", id: msg.id, result: starterNode });
  else if (msg.method) target.postMessage({ jsonrpc: "2.0", id: msg.id, result: { ok: true } });
};
self.onmessage = (e) => {
  const p = e.ports && e.ports[0];
  if (p) {
    p.onmessage = (ev) => handleRpc(p, ev.data);
    p.postMessage({ type: "marrow:ready", nonce: String((e.data && e.data.nonce) || "") });
    return;
  }
  handleRpc(self, e.data);
};
