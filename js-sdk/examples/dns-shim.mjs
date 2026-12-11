import dns from 'node:dns';
import { syncBuiltinESMExports } from 'node:module';
const ip = process.env.DEVBOX_GATEWAY_IP;
if (ip) {
  const orig = dns.lookup;
  dns.lookup = function (hostname, ...args) {
    const [label, domain] = hostname.toLowerCase().split('.', 2);
    return orig.call(this, domain !== undefined && label.endsWith('-49983') ? ip : hostname, ...args);
  };
  syncBuiltinESMExports();
}
