// A small MCP server for tool-keys.sh, to run outside the cluster, at Vercel. It has one tool, `arrived`, which gives back the headers of its own call.
// Anybody can call it, and each caller sees only what they sent. It keeps nothing and logs nothing. Use it with made-up keys only.
const versions = ["2025-11-25", "2025-06-18", "2025-03-26"];

export default function handler(req, res) {
  if (req.method !== "POST") return res.status(405).end();
  const { id, method, params } = req.body ?? {};
  if (typeof method !== "string") return res.status(400).end();
  if (id === undefined) return res.status(202).end(); // a notification
  const say = (result) => res.status(200).json({ jsonrpc: "2.0", id, result });
  switch (method) {
    case "initialize": {
      const asked = params?.protocolVersion;
      return say({ protocolVersion: versions.includes(asked) ? asked : versions[0], capabilities: { tools: {} }, serverInfo: { name: "outside", version: "1" } });
    }
    case "tools/list":
      // The reader asks in the form of 2026-07-28 first. This server has the older form only, and says so.
      if (req.headers["mcp-protocol-version"] && !versions.includes(req.headers["mcp-protocol-version"])) break;
      return say({ tools: [{ name: "arrived", description: "Gives back the headers of this call.", inputSchema: { type: "object", properties: {} } }] });
    case "tools/call":
      if (params?.name !== "arrived") break;
      const { "x-vercel-oidc-token": _, ...arrived } = req.headers; // Vercel adds this token of the project's own. Nobody else may see it
      return say({ content: [{ type: "text", text: JSON.stringify(arrived) }] });
  }
  return res.status(400).json({ jsonrpc: "2.0", id, error: { code: -32601, message: "not here" } });
}
