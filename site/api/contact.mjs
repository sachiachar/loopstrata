// Sends a message from the website's contact form to the project, by email through Resend.
// Settings, in Vercel's environment variables:
//   RESEND_API_KEY  a Resend key that may only send
//   CONTACT_TO      who receives the messages
//   CONTACT_FROM    the sender, on a domain that Resend has verified, such as "Loopstrata <contact@loopstrata.org>"
// What people write stays out of the logs: only states and status codes are logged.

const TOPICS = {
  process: "A process for agents",
  demo: "See the console",
  product: "Connect a product",
  security: "Security: a vulnerability",
  other: "Something else",
};
const LIMITS = { name: 100, email: 200, message: 5000 };
const EMAIL = /^[^\s@<>"]+@[^\s@<>"]+\.[^\s@<>"]+$/;

export async function POST(request) {
  const wantsJson = (request.headers.get("accept") || "").includes("application/json");
  const answer = (status, state) =>
    wantsJson
      ? Response.json({ state }, { status })
      : new Response(null, { status: 303, headers: { location: `/?sent=${state}#contact` } });

  // A form on another website may not post here.
  const origin = request.headers.get("origin");
  if (origin && new URL(origin).host !== new URL(request.url).host) return answer(403, "refused");

  let form;
  try {
    form = await readForm(request);
  } catch {
    return answer(400, "invalid");
  }
  // People don't see the field "website". A program that fills it in gets a success, and nothing is sent.
  if (form.website) return answer(200, "ok");

  const topic = TOPICS[form.topic] ? form.topic : null;
  const name = form.name.trim(), email = form.email.trim(), message = form.message.trim();
  if (!topic || !name || name.length > LIMITS.name || email.length > LIMITS.email || !EMAIL.test(email)
      || message.length < 10 || message.length > LIMITS.message) {
    return answer(422, "invalid");
  }

  const { RESEND_API_KEY: key, CONTACT_TO: to, CONTACT_FROM: from } = process.env;
  if (!key || !to || !from) {
    console.error("contact: not configured");
    return answer(503, "failed");
  }

  // The subject comes from the topic only, never from what was typed.
  const sent = await fetch("https://api.resend.com/emails", {
    method: "POST",
    headers: { authorization: `Bearer ${key}`, "content-type": "application/json" },
    body: JSON.stringify({
      from,
      to: [to],
      reply_to: email,
      subject: `[Loopstrata] ${TOPICS[topic]}`,
      text: `From: ${name} <${email}>\nTopic: ${TOPICS[topic]}\n\n${message}\n`,
    }),
  }).catch(() => null);
  if (!sent || !sent.ok) {
    console.error(`contact: Resend answered ${sent ? sent.status : "nothing"}`);
    return answer(502, "failed");
  }
  return answer(200, "ok");
}

async function readForm(request) {
  const type = request.headers.get("content-type") || "";
  const raw = type.includes("application/json")
    ? await request.json()
    : Object.fromEntries((await request.formData()).entries());
  const text = (k) => (typeof raw[k] === "string" ? raw[k] : "");
  return { topic: text("topic"), name: text("name"), email: text("email"), message: text("message"), website: text("website") };
}
