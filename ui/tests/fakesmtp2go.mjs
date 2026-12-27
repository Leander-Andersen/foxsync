// A made-up smtp2go for agent/scripts/e2e-mail.sh: takes the send request of the local test Worker on this machine.
// GET /seen lists what arrived; PUT /answer {status, body} says what the next requests get. Prints its port.
import http from "node:http";

const taken = { status: 200, body: { request_id: "r", data: { succeeded: 1, failed: 0, failures: [], email_id: "x" } } };
let answer = taken;
const seen = [];

const server = http.createServer((req, res) => {
  let data = "";
  req.on("data", (c) => (data += c));
  req.on("end", () => {
    const send = (status, body) => {
      res.writeHead(status, { "content-type": "application/json" });
      res.end(JSON.stringify(body));
    };
    if (req.url === "/seen") return send(200, seen);
    if (req.url === "/answer") {
      answer = data === "" ? taken : JSON.parse(data);
      return send(200, {});
    }
    seen.push({ path: req.url, key: req.headers["x-smtp2go-api-key"], body: JSON.parse(data) });
    send(answer.status, answer.body);
  });
});
server.listen(0, "127.0.0.1", () => console.log(server.address().port));
