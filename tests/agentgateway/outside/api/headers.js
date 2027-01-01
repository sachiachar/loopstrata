// Gives back the header x-key of a GET, to show what an egress gateway added to a call. Anybody can call it, and each caller sees only what they sent.
// Never give back all headers: Vercel adds a token of the project's own, x-vercel-oidc-token. It keeps nothing and logs nothing. Use it with made-up keys only.
export default function handler(req, res) {
  if (req.method !== "GET") return res.status(405).end();
  return res.status(200).json({ "x-key": req.headers["x-key"] ?? null });
}
