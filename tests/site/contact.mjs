// Tries the website's contact function with a stand-in for Resend. tests/schema/test_site.py runs it with Node.
import assert from "node:assert/strict";
import { POST } from "../../site/api/contact.mjs";

const calls = [];
let resend = () => new Response('{"id":"1"}', { status: 200 });
globalThis.fetch = async (url, init) => {
  calls.push({ url, body: JSON.parse(init.body), auth: init.headers.authorization });
  return resend();
};
console.error = () => {};

const good = { topic: "security", name: "Ana", email: "ana@example.net", message: "The gateway lets this through." };
const post = (fields, headers = {}) =>
  POST(new Request("https://loopstrata.org/api/contact", {
    method: "POST",
    headers: { accept: "application/json", "content-type": "application/json", origin: "https://loopstrata.org", ...headers },
    body: JSON.stringify(fields),
  }));
const state = async (reply) => [reply.status, (await reply.json()).state];

Object.assign(process.env, { RESEND_API_KEY: "re_test", CONTACT_TO: "team@example.net", CONTACT_FROM: "Loopstrata <contact@example.net>" });

// A good message is sent, to the configured address, with the visitor as the reply-to.
assert.deepEqual(await state(await post(good)), [200, "ok"]);
assert.equal(calls.length, 1);
assert.equal(calls[0].url, "https://api.resend.com/emails");
assert.equal(calls[0].auth, "Bearer re_test");
assert.deepEqual(calls[0].body.to, ["team@example.net"]);
assert.equal(calls[0].body.reply_to, "ana@example.net");
assert.equal(calls[0].body.subject, "[Loopstrata] Security: a vulnerability");
assert.match(calls[0].body.text, /The gateway lets this through\./);

// What must be refused sends nothing.
calls.length = 0;
for (const [fields, headers, expected] of [
  [good, { origin: "https://example.net" }, [403, "refused"]],
  [{ ...good, topic: "sales" }, {}, [422, "invalid"]],
  [{ ...good, email: "not an address" }, {}, [422, "invalid"]],
  [{ ...good, name: "x".repeat(101) }, {}, [422, "invalid"]],
  [{ ...good, message: "short" }, {}, [422, "invalid"]],
  [{ ...good, message: "x".repeat(5001) }, {}, [422, "invalid"]],
  [{ ...good, name: "Ana\nBcc: all@example.net" , topic: "nothing" }, {}, [422, "invalid"]],
  [{ ...good, website: "https://spam.example.net" }, {}, [200, "ok"]],
]) {
  assert.deepEqual(await state(await post(fields, headers)), expected, JSON.stringify(fields));
}
assert.equal(calls.length, 0);

// The subject never holds what was typed.
await post({ ...good, topic: "other", name: "Ana\r\nBcc: all@example.net" });
assert.equal(calls.pop().body.subject, "[Loopstrata] Something else");

// Without its settings, or when Resend refuses, the visitor is told that it failed.
resend = () => new Response("{}", { status: 403 });
assert.deepEqual(await state(await post(good)), [502, "failed"]);
delete process.env.RESEND_API_KEY;
assert.deepEqual(await state(await post(good)), [503, "failed"]);

// A form posted without the script gets the page back, with the state.
process.env.RESEND_API_KEY = "re_test";
resend = () => new Response('{"id":"2"}', { status: 200 });
const plain = await POST(new Request("https://loopstrata.org/api/contact", {
  method: "POST",
  headers: { origin: "https://loopstrata.org" },
  body: new URLSearchParams(good),
}));
assert.equal(plain.status, 303);
assert.equal(plain.headers.get("location"), "/?sent=ok#contact");

console.log("ok: the contact function sends what's valid, and refuses the rest");
