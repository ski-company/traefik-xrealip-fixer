import http from "k6/http";
import { Counter } from "k6/metrics";
import { check, sleep } from "k6";

const smoke = __ENV.SMOKE === "1";
const hosts = {baseline: "baseline.local", plugin: "whoami1.local", geoip: "geoip.local"};
const routes = Object.keys(hosts);
const attempts = new Counter("route_requests");
const base = __ENV.TARGET_URL || "http://traefik/";
const success = http.expectedStatuses(200);
const rejected = http.expectedStatuses(410);

const thresholds = {
  "http_req_failed{phase:test}": ["rate==0"],
  checks: ["rate==1"],
};
if (!smoke) {
  for (const route of routes) {
    thresholds[`route_requests{route:${route}}`] = ["count>0"];
    thresholds[`http_req_duration{route:${route}}`] = ["p(95)<300", "p(99)<500"];
  }
}

export const options = {
  setupTimeout: "90s",
  ...(smoke ? { vus: 1, iterations: 20 } : { stages: [
    { duration: "10s", target: 20 },
    { duration: "30s", target: 50 },
    { duration: "20s", target: 100 },
    { duration: "10s", target: 200 },
    { duration: "10s", target: 0 },
  ] }),
  summaryTrendStats: ["avg", "med", "p(95)", "p(99)", "count"],
  thresholds,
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

function liveEdges() {
  const feeds = http.batch([
    "https://www.cloudflare.com/ips-v4",
    "https://www.cloudflare.com/ips-v6",
    "https://ip-ranges.amazonaws.com/ip-ranges.json",
  ]);
  if (feeds.some(r => r.status !== 200)) throw new Error("CDN feeds unavailable");
  const aws = feeds[2].json();
  const origin = entry => entry.service === "CLOUDFRONT_ORIGIN_FACING";
  const prefixes = [feeds[0].body.trim(), feeds[1].body.trim(),
    aws.prefixes.find(origin).ip_prefix, aws.ipv6_prefixes.find(origin).ipv6_prefix];
  return prefixes.map(prefix => prefix.split("/")[0]);
}

function headersFor({provider, ip, edge}, host) {
  const headers = {
    Host: host,
    "X-Forwarded-For": "203.0.113.99, " + (edge || ip),
    "X-Country": "stale",
  };
  if (provider === "cloudflare" || provider === "conflict") headers["CF-Connecting-IP"] = ip;
  if (provider === "cloudfront" || provider === "conflict") headers["CloudFront-Viewer-Address"] = ip + ":443";
  return headers;
}

function waitFor(host, sample) {
  for (let i = 0; i < 30; i++) {
    const res = http.get(base, {
      headers: headersFor(sample, host), timeout: "2s", responseCallback: null,
      tags: { phase: "startup" },
    });
    if (res.status === 200 && (host !== hosts.geoip || res.body.includes("X-Country: FR")) &&
        (!sample.edge || res.body.includes("X-Realip-Fixer-Provider: " + sample.provider))) return;
    sleep(0.5);
  }
  throw new Error(host + " unavailable for " + sample.provider + " " + sample.edge);
}

export function setup() {
  for (const host of [...Object.values(hosts), "whoami2.local"]) waitFor(host, scenarios[0]);
  if (!smoke) {
    // Probe each family through Traefik before collecting latency samples.
    const edges = liveEdges();
    scenarios.filter(s => s.edge && s.provider !== "conflict").forEach((sample, i) => {
      sample.edge = edges[i];
      waitFor(hosts.plugin, sample);
    });
  }
  return scenarios;
}

export default function (samples) {
  const idx = __VU + __ITER;
  if (smoke) {
    request(samples[mix[idx % mix.length]], "plugin", Math.floor(idx / mix.length) % 2 ? hosts.plugin : "whoami2.local");
    request(samples[mix[idx % mix.length]], "geoip", hosts.geoip);
    request(samples[idx % 6], "baseline", hosts.baseline);
    return;
  }
  // Rotate order to spread connection reuse and scheduling effects evenly.
  // Exclude conflicts: only the baseline would contact the backend.
  const sample = samples[mix[idx % (mix.length - 1)]];
  for (let i = 0; i < routes.length; i++) {
    const route = routes[(idx + i) % routes.length];
    request(sample, route, hosts[route]);
  }
}

function request({provider, ip, edge}, route, host) {
  const reject = provider === "conflict";
  const res = http.get(base, {
    headers: headersFor({provider, ip, edge}, host),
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
