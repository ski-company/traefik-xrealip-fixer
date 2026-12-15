import http from "k6/http";
import { check, sleep } from "k6";

const base = __ENV.TARGET_URL || "http://traefik/";
const success = http.expectedStatuses(200);
const rejected = http.expectedStatuses(410);

export const options = {
  ...(__ENV.SMOKE === "1" ? { vus: 1, iterations: 20 } : { stages: [
    { duration: "10s", target: 20 },
    { duration: "30s", target: 50 },
    { duration: "20s", target: 100 },
    { duration: "10s", target: 200 },
    { duration: "10s", target: 0 },
  ] }),
  thresholds: {
    "http_req_failed{phase:test}": ["rate==0"],
    "http_req_duration{phase:test}": ["p(95)<300", "p(99)<500"],
    checks: ["rate==1"],
  },
};

// These test-only edges match dynamic.yml even while the feeds are offline.
const scenarios = [
  { provider: "direct", ip: "203.0.113.1" },
  { provider: "direct", ip: "2001:db8::1" },
  { provider: "cloudflare", ip: "203.0.113.2", edge: "192.0.2.10" },
  { provider: "cloudflare", ip: "2001:db8::2", edge: "2001:db8:1::10" },
  { provider: "cloudfront", ip: "203.0.113.3", edge: "198.51.100.20" },
  { provider: "cloudfront", ip: "2001:db8::3", edge: "198.51.100.20" },
  { provider: "conflict", ip: "203.0.113.4", edge: "192.0.2.10" },
];

// Keep the 40/30/20/10 traffic mix. Exercise both routers and address families.
const mix = [0, 1, 0, 1, 2, 3, 2, 4, 5, 6];

// Wait for both routers before measuring. Readiness requests are excluded from thresholds.
export function setup() {
  for (const host of ["whoami1.local", "whoami2.local"]) {
    let ready = false;
    for (let i = 0; i < 30; i++) {
      const res = http.get(base, {
        headers: { Host: host }, timeout: "2s", responseCallback: null,
        tags: { phase: "startup" },
      });
      if (res.status === 200) { ready = true; break; }
      sleep(0.5);
    }
    if (!ready) throw new Error(host + " unavailable");
  }
}

export default function () {
  const idx = __VU + __ITER;
  const { provider, ip, edge } = scenarios[mix[idx % mix.length]];
  const reject = provider === "conflict";
  const headers = {
    Host: Math.floor(idx / mix.length) % 2 ? "whoami1.local" : "whoami2.local",
    "X-Forwarded-For": "203.0.113.99, " + (edge || ip),
    "X-Country": "stale",
  };
  if (provider === "cloudflare" || reject) headers["CF-Connecting-IP"] = ip;
  if (provider === "cloudfront" || reject) headers["CloudFront-Viewer-Address"] = ip + ":443";

  const res = http.get(base, {
    headers,
    tags: { provider, phase: "test" },
    responseCallback: reject ? rejected : success,
  });
  check(res, { "expected status": (r) => r.status === (reject ? 410 : 200) });
  if (reject || res.status !== 200) return;

  const body = res.body || "";
  const lines = body.split(/\r?\n/);
  check(res, {
    "client IP": () => lines.includes("X-Real-Ip: " + ip),
    "forwarded chain": () => lines.includes("X-Forwarded-For: " + ip + ", 172.30.251.10"),
    "provider": () => lines.includes("X-Realip-Fixer-Provider: " + provider),
    "trusted": () => lines.includes("X-Realip-Fixer-Trusted: yes"),
    "no raw CDN headers or stale country": () =>
      !/^(?:cf-connecting-ip:|cloudfront-viewer-address:|x-country: stale)/im.test(body),
  });
}
