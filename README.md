![Traefik XRealIP Fixer Banner](https://raw.githubusercontent.com/ski-company/traefik-xrealip-fixer/master/.assets/traefik-xrealip-fixer-logo.png)

# Traefik XRealIP Fixer

Traefik middleware that rebuilds a trustworthy client IP by inspecting:
- Cloudflare / CloudFront headers,
- the remote socket,
- a controlled reverse scan of `X-Forwarded-For` (closest hop first, depth-limited).

Each request is marked with `X-Realip-Fixer-Trusted` (`yes`/`no`), `X-Realip-Fixer-Provider` (`cloudflare`/`cloudfront`/`direct`/`unknown`), and `X-Country` when GeoLite2 Country can resolve the validated IP. `X-Real-IP` / `X-Forwarded-For` are rewritten for downstream services.

## How it works

- Without an intermediate proxy, keep `directDepth: 0`. The socket identifies the visitor or CDN edge.
- Behind an ALB, restrict both Traefik's `forwardedHeaders.trustedIPs` and the plugin's `trustedProxies` to the actual transport proxies. Each proxy must append its peer to XFF (ALB `append` mode). Restrict network access to those proxies.
- Positive depth without `trustedProxies` prevents middleware initialization. For one ALB, keep `directDepth: 1` and configure the observed proxy CIDRs before upgrading. Replace the example network below.
- XFF traversal stops at the first untrusted or invalid hop. Multiple XFF fields are ignored. The resulting edge must belong to the advertised CDN. Use `trustip` only for additional CDN ranges. An invalid viewer address falls back to the validated edge.
- At startup, the plugin downloads CDN lists in parallel even when `autoRefresh` is disabled. Direct traffic continues immediately. GeoLite2 adds `X-Country` once its database is available.
- With `startupMode: allowAll` (default), any IPv4 or IPv6 edge can pass for up to 10 seconds during the first download of its list. The plugin strips CDN headers, sets X-Real-IP and XFF to the edge address and reports `Trusted=no` and `Provider=unknown`. Explicit `trustip` ranges remain verified. For CDN-only sites, also restrict access at the origin.
- With `startupMode: denyAll`, unverified CDN traffic immediately receives HTTP 503. Both modes allow direct traffic and explicit `trustip` matches.
- The window closes on the first success or failure. Retries and router reloads never reopen it.
- With `autoRefresh`, each source retains its last valid copy and retries after failure with a delay growing from 5 s to 5 min plus 0–25% jitter. The regular interval must be at least 1 s and less than 90 days. Updates dropping more than 50% of the ranges are rejected. Lists expire after 90 days.

## Plugin configuration (dynamic.yml)
```yaml
http:
  middlewares:
    xrealip-fixer:
      plugin:
        xrealip-fixer:
          startupMode: allowAll
          autoRefresh: true            # periodic refresh of CF/CFN CIDRs and GeoLite2 Country
          refreshInterval: 30m         # Go duration, e.g. "12h", "30m"
          directDepth: 1
          trustedProxies: ["192.0.2.0/24"]
          geoLite2LicenseKey: ""       # optional: MaxMind license key
          geoLite2DownloadURL: ""      # optional: MaxMind-compatible download endpoint override
          trustip:                     # optional: extra CIDRs to trust per provider
            cloudflare:
              - "203.0.113.0/24"
            cloudfront:
              - "198.51.100.0/24"
          debug: false
```

### Headers added / rewritten
- `X-Real-IP`: validated client IP.
- `X-Forwarded-For`: selected client IP.
- `X-Realip-Fixer-Trusted`: `yes` or `no`.
- `X-Realip-Fixer-Provider`: `cloudflare`, `cloudfront`, `direct`, `unknown`.
- `X-Country`: ISO country code from MaxMind GeoLite2 Country for the validated client IP, when available.

### Response codes
- 410 Gone for an edge outside the advertised CDN.
- 503 Service Unavailable for missing or expired CDN ranges outside the applicable startup window without a matching explicit CIDR.

## Local Traefik example (excerpt)
Static (`traefik-test/traefik.yml`) to enable local plugin:
```yaml
experimental:
  localPlugins:
    xrealip-fixer:
      moduleName: github.com/ski-company/traefik-xrealip-fixer
```
Dynamic (`traefik-test/dynamic.yml`):
```yaml
http:
  middlewares:
    xrealip-fixer:
      plugin:
        xrealip-fixer:
          startupMode: allowAll
          autoRefresh: true
          refreshInterval: 30m
          directDepth: 1
          trustedProxies: ["172.16.0.0/12"] # Docker only
          geoLite2LicenseKey: ""
          debug: false

  routers:
    whoami-router:
      rule: Host(`whoami.local`)
      entryPoints: [web]
      service: whoami-svc
      middlewares: [xrealip-fixer]
```

## Dev / local test
- `docker compose -f docker-compose-test.yml up -d` (Traefik + whoami1 + whoami2 + plugin source mounted).
- k6 benchmark (profile `bench`):  
  `docker compose -f docker-compose-test.yml --profile bench run --rm k6`  
  The script runs fixed load stages (warm-up → 200 VUs peak). Optional env overrides: `TARGET_URL=http://traefik/`, `XFF="203.0.113.10, 10.0.0.1"`.

## Config fields (struct `Config`)
- `trustip`: map provider → extra CIDRs.
- `startupMode` (string) — `allowAll` / `denyAll`.
- `autoRefresh` (bool), `refreshInterval` (Go duration).
- `directDepth` (int), `trustedProxies` (CIDR[]) — XFF hop limit and allowed proxies for direct and CDN traffic.
- `geoLite2LicenseKey`: MaxMind license key used to download GeoLite2 Country.
- `geoLite2DownloadURL`: optional MaxMind-compatible endpoint override. If empty, MaxMind's default endpoint is used.
- `debug` (bool).

## Licence
MIT

---

See `README.fr.md` for the French version.
