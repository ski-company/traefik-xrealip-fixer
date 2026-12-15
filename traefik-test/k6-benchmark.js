import http from "k6/http";
import { Counter } from "k6/metrics";
import { check, sleep } from "k6";

const smoke = __ENV.SMOKE === "1";
const routes = ["baseline", "plugin", "geoip"];
const hosts = {baseline: "baseline.local", plugin: "whoami1.local", geoip: "geoip.local"};
const attempts = new Counter("route_requests");
const base = __ENV.TARGET_URL || "http://traefik/";
const success = http.expectedStatuses(200);
const rejected = http.expectedStatuses(410);

export const options = {
  ...(smoke ? { vus: 1, iterations: 20 } : { stages: [
    { duration: "10s", target: 20 },
    { duration: "30s", target: 50 },
    { duration: "20s", target: 100 },
    { duration: "10s", target: 200 },
    { duration: "10s", target: 0 },
  ] }),
  summaryTrendStats: ["avg", "med", "p(95)", "p(99)", "count"],
  thresholds: {
    "http_req_failed{phase:test}": ["rate==0"],
    ...(smoke ? {} : {
      "route_requests{route:baseline}": ["count>0"],
      "route_requests{route:plugin}": ["count>0"],
      "route_requests{route:geoip}": ["count>0"],
      "http_req_duration{route:baseline}": ["p(95)<300", "p(99)<500"],
      "http_req_duration{route:plugin}": ["p(95)<300", "p(99)<500"],
      "http_req_duration{route:geoip}": ["p(95)<300", "p(99)<500"],
    }),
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

// Wait for a successful country lookup before collecting any latency samples.
export function setup() {
  for (const host of [...Object.values(hosts), "whoami2.local"]) {
    let ready = false;
    for (let i = 0; i < 30; i++) {
      const res = http.get(base, {
        headers: { Host: host, "X-Forwarded-For": "203.0.113.1" }, timeout: "2s", responseCallback: null,
        tags: { phase: "startup" },
      });
      if (res.status === 200 && (host !== hosts.geoip || res.body.includes("X-Country: FR"))) {
        ready = true;
        break;
      }
      sleep(0.5);
    }
    if (!ready) throw new Error(host + " unavailable");
  }
}

export default function () {
  const idx = __VU + __ITER;
  if (smoke) {
    request(scenarios[mix[idx % mix.length]], "plugin", Math.floor(idx / mix.length) % 2 ? hosts.plugin : "whoami2.local");
    request(scenarios[mix[idx % mix.length]], "geoip", hosts.geoip);
    request(scenarios[idx % 6], "baseline", hosts.baseline);
    return;
  }
  // Rotate order to spread connection reuse and scheduling effects evenly.
  // Exclude conflicts: only the baseline would contact the backend.
  const sample = scenarios[mix[idx % (mix.length - 1)]];
  for (let i = 0; i < routes.length; i++) {
    const route = routes[(idx + i) % routes.length];
    request(sample, route, hosts[route]);
  }
}

function request({provider, ip, edge}, route, host) {
  const reject = provider === "conflict";
  const headers = {
    Host: host,
    "X-Forwarded-For": "203.0.113.99, " + (edge || ip),
    "X-Country": "stale",
  };
  if (provider === "cloudflare" || reject) headers["CF-Connecting-IP"] = ip;
  if (provider === "cloudfront" || reject) headers["CloudFront-Viewer-Address"] = ip + ":443";

  const res = http.get(base, {
    headers,
    tags: { provider, phase: "test", route },
    responseCallback: reject ? rejected : success,
  });
  attempts.add(1, {route});
  check(res, { "expected status": (r) => r.status === (reject ? 410 : 200) });
  if (reject || res.status !== 200) return;

  const body = res.body || "";
  if (route === "baseline") {
    check(res, { "baseline bypasses plugin": () => !/^X-Realip-Fixer-/im.test(body) && body.includes("X-Country: stale") });
    return;
  }
  const lines = body.split(/\r?\n/);
  const xff = lines.filter(line => /^X-Forwarded-For:/i.test(line));
  check(res, {
    "country": () => route === "geoip" ? lines.includes("X-Country: FR") : !/^X-Country:/im.test(body),
    "client IP": () => lines.includes("X-Real-Ip: " + ip),
    "single client IP in XFF": () => xff.length === 1 && xff[0] === "X-Forwarded-For: " + ip,
    "provider": () => lines.includes("X-Realip-Fixer-Provider: " + provider),
    "trusted": () => lines.includes("X-Realip-Fixer-Trusted: yes"),
    "no raw CDN headers or stale country": () =>
      !/^(?:cf-connecting-ip:|cloudfront-viewer-address:|x-country: stale)/im.test(body),
  });
}
