// The real connection: Cloudflare's TCP sockets. The certificate is checked against the public roots and the name we
// connect to, and that cannot be switched off.
// https://developers.cloudflare.com/workers/runtime-apis/tcp-sockets/
import { connect } from "cloudflare:sockets";
import type { Transport } from "./smtp";

export const socketTransport: Transport = (hostname, port, tls) => {
  const quiet = (s: Socket) => {
    s.opened.catch(() => {});
    s.closed.catch(() => {});
    return s;
  };
  let socket = quiet(connect({ hostname, port }, { secureTransport: tls ? "on" : "starttls", allowHalfOpen: false }));
  let reader = socket.readable.getReader();
  let writer = socket.writable.getWriter();
  return {
    opened: async () => void (await socket.opened),
    read: async () => {
      const r = await reader.read();
      return r.done ? null : (r.value as Uint8Array);
    },
    write: (data) => writer.write(data),
    startTls: async () => {
      reader.releaseLock();
      writer.releaseLock();
      socket = quiet(socket.startTls());
      reader = socket.readable.getReader();
      writer = socket.writable.getWriter();
      await socket.opened;
    },
    close: () => socket.close(),
  };
};
