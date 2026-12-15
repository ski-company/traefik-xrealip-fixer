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
- XFF traversal stops at the first untrusted or invalid hop. Traefik may merge multiple XFF fields before the plugin runs. If the plugin still receives separate values, it ignores the chain. The resulting edge must belong to the advertised CDN. Use `trustip` only for additional CDN ranges.
- If a trusted proxy supplies no usable XFF chain or the depth limit leaves a proxy as the source, the last identified proxy is used with `Trusted=no` and `Provider=unknown`. In this case, requests carrying CDN headers receive HTTP 410.
- [Cloudflare](https://developers.cloudflare.com/fundamentals/reference/http-headers/#cf-connecting-ip) must supply the visitor’s IP address without a port in `CF-Connecting-IP`.
- Configure the [CloudFront origin request policy](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/adding-cloudfront-headers.html) to send `CloudFront-Viewer-Address` with the source port. For IPv6, the last component is the port, with or without brackets around the address. In XFF, IPv6 with a port requires brackets.
- CloudFront edges are checked against the IPv4 and IPv6 `CLOUDFRONT_ORIGIN_FACING` ranges in the [AWS catalogue](https://ip-ranges.amazonaws.com/ip-ranges.json).
- The plugin strips both CDN headers before forwarding. Applications should read `X-Real-IP` and check `X-Realip-Fixer-Trusted`.
- At startup, the plugin downloads CDN lists in parallel even when `autoRefresh` is disabled. Direct traffic continues immediately. GeoLite2 adds `X-Country` once its database is available.
- With `startupMode: allowAll` (default), any IPv4 or IPv6 edge can pass for up to 10 seconds during the first download of its list. The plugin strips CDN headers, sets X-Real-IP and XFF to the edge address and reports `Trusted=no` and `Provider=unknown`. Explicit `trustip` ranges remain verified. For CDN-only sites, also restrict access at the origin.
- With `startupMode: denyAll`, unverified CDN traffic immediately receives HTTP 503. Both modes allow direct traffic and explicit `trustip` matches.
- The window closes on the first success or failure. Retries and router reloads never reopen it.
- With `autoRefresh: false`, each source (CDN and GeoLite2 when enabled) retries a failed initial download until it succeeds. Retries never reopen the `allowAll` window. This instance requests no periodic updates.
- With `autoRefresh`, each source retains its last valid copy and retries after failure with a delay growing from 5 s to 5 min plus 0–25% jitter. The regular interval must be at least 1 s and less than 90 days. Each valid list immediately replaces the previous one, regardless of its size.
- By default, GeoLite2 downloads the database once per new in-memory cache. If the response includes a valid `Last-Modified` date, subsequent updates use `HEAD` and skip the download unless the database is newer. A missing or invalid date or unsupported `HEAD` (405/501) falls back to `GET`.
- On a GeoLite2 HTTP 429, the plugin waits at least the `Retry-After` delay (seconds or HTTP date), or one hour without a valid positive delay. The last valid database stays active. Without a database, requests continue without `X-Country`. Without S3, a new pod starts with no cached data or retry deadline.
- **CDN lists expire 90 days after their last successful update, even with `autoRefresh: false`.** Unless another middleware refreshes the shared list, affected CDN requests return HTTP 503 after expiry except for ranges explicitly trusted via `trustip`. Keep `autoRefresh: true` (default) on long-running instances.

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
          geoLite2S3: false
          geoLite2Enabled: false
          geoLite2DownloadURL: ""      # optional: MaxMind-compatible download endpoint override
          trustip:                     # optional: extra CIDRs to trust per provider
            cloudflare:
              - "203.0.113.0/24"
            cloudfront:
              - "198.51.100.0/24"
          debug: false
```

### MaxMind license key

Remove the inline license key and inject `XREALIP_GEOLITE2_LICENSE_KEY` from a Secret into the Traefik container. Without S3, set `geoLite2Enabled: true` on the relevant middleware instances. A missing key prevents their initialization. For an HTTPS mirror, also set `XREALIP_GEOLITE2_DOWNLOAD_URL` on the pod to the exact `geoLite2DownloadURL` value.

### Optional GeoLite2 S3 cache

Set only `geoLite2S3: true` to use the official MaxMind endpoint with S3. Inject all three keys from a [Kubernetes Secret](https://kubernetes.io/docs/concepts/configuration/secret/) in the Traefik namespace using the names `XREALIP_GEOLITE2_LICENSE_KEY`, `XREALIP_AWS_ACCESS_KEY_ID` and `XREALIP_AWS_SECRET_ACCESS_KEY`. Restart pods after rotation.

```yaml
# Traefik container
envFrom:
  - secretRef:
      name: xrealip-geoip
env:
  - name: XREALIP_S3_BUCKET
    value: example-geoip-staging
  - name: XREALIP_S3_REGION
    value: eu-west-3
```

Use a separate dedicated private bucket without dots in its name, Secret and IAM key pair per environment. Replace the example bucket and adjust the region. Grant `s3:GetObject` and `s3:PutObject` only on `traefik/GeoLite2-Country.mmdb` and `traefik/refresh.json`, plus `s3:ListBucket` on that bucket to [distinguish missing objects from denied access](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html). Plugins in the same process can read its environment.

The plugin checks S3 in the background on startup and at each refresh. A five-minute lease using [conditional writes](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes.html) coordinates MaxMind downloads. Other pods pick up the latest valid database and shared 429 deadline on their next sync. If S3 is unavailable, the plugin keeps its in-memory database or serves without `X-Country` and retries without contacting MaxMind. Visitor requests only access memory.

### Headers added / rewritten
- `X-Real-IP`: selected address. Use this value to identify the visitor only when `X-Realip-Fixer-Trusted: yes`.
- `X-Forwarded-For`: the plugin replaces the chain with the selected address. By default, Traefik then appends the immediate peer IP. For example, the backend receives `203.0.113.1, 172.30.251.10` for visitor `203.0.113.1` behind proxy `172.30.251.10`. Direct connections can show the same IP twice.
- `X-Realip-Fixer-Trusted`: `yes` or `no`.
- `X-Realip-Fixer-Provider`: `cloudflare`, `cloudfront`, `direct`, `unknown`.
- `X-Country`: ISO country code from MaxMind GeoLite2 Country for the validated client IP, when available.

To preserve only the value set by the plugin, [Traefik 3.7](https://doc.traefik.io/traefik/v3.7/reference/install-configuration/entrypoints/) supports `entryPoints.web.forwardedHeaders.notAppendXForwardedFor: true` in the static configuration. This applies to every route on the `web` entry point, including routes without this middleware.

### Response codes
- 410 Gone for conflicting or duplicate CDN headers, unrecognized edges or an invalid viewer address from a verified edge.
- 503 Service Unavailable for missing or expired CDN ranges outside the applicable startup window without a matching explicit CIDR.

## Local tests

The test stack uses Traefik’s [static configuration](traefik-test/traefik.yml) and [routes and middleware](traefik-test/dynamic.yml). `mage integration` uses fixed edges via `trustip` and works even when the CDN feeds are unavailable. The load test requires HTTPS access to Cloudflare and AWS. Before collecting samples, k6 verifies that Traefik recognizes an IPv4 and an IPv6 edge from each provider.

The load test compares three routes to the same whoami backend. `baseline` bypasses the plugin, `plugin` resolves the IP and `geoip` adds the country. A Go server serves a synthetic MMDB over HTTPS without a MaxMind key. Measurements start only after `X-Country: FR` appears. Run `mage integration` to check HTTP 410 responses separately.

`mage benchmark` subtracts the `baseline` p95 and p99 from the corresponding percentiles of `plugin` and `geoip`. It fails if any difference exceeds 10 ms at p95 or 25 ms at p99, or if a measurement is missing. To change the limits in milliseconds, run e.g. `MAX_OVERHEAD_P95_MS=5 MAX_OVERHEAD_P99_MS=15 mage benchmark`.

Requests alternate on a shared test stack, so per-route throughput reflects the shared load. The synthetic database is smaller than the production database.

```bash
go test -race ./...
go test -bench=BenchmarkServe -benchmem ./internal/ipfinder
docker compose -f docker-compose-test.yml up --build -d
docker compose -f docker-compose-test.yml --profile bench run --rm k6
docker compose -f docker-compose-test.yml down --volumes
```

## GitHub Actions and Mage

Install Go, Docker Compose and the [CI tools](.github/workflows/ci.yml). Run `mage` to reproduce the checks performed on every push and pull request. This runs gofmt in check mode, go vet, golangci-lint, race tests, govulncheck, compilation and integration tests. `mage integration` sends 60 k6 requests through Traefik 3.7.20 with `notAppendXForwardedFor: true` and verifies that plugin routes forward a single `X-Forwarded-For` header containing only the client IP.

Tags and manual runs also execute `mage benchmark` for Go benchmarks and an 80-second load test. Use `mage -l` to list targets. Both Docker tests stop the test stack on exit. Mage publishes no host ports. For manual Docker Compose runs, set `TEST_HTTP_PORT` and `TEST_DASHBOARD_PORT` to change the default ports 80 and 8080.

## Config fields (struct `Config`)
- `trustip`: map provider → extra CIDRs.
- `startupMode` (string) — `allowAll` / `denyAll`.
- `autoRefresh` (bool), `refreshInterval` (Go duration).
- `directDepth` (int), `trustedProxies` (CIDR[]) — XFF hop limit and allowed proxies for direct and CDN traffic.
- `geoLite2Enabled` enables GeoLite2 without S3. `geoLite2S3` enables GeoLite2 with S3. Both default to false.
- `geoLite2DownloadURL` — trusted HTTPS endpoint that receives the license key. Redirects stay on the same origin except for [MaxMind storage](https://dev.maxmind.com/geoip/updating-databases/). The archive and database are each limited to 128 MiB and the decompressed stream to 160 MiB. Country selection prefers geographic country, then registered country, then represented country.
- `debug` includes peer and edge IPs in sampled rejection logs for this middleware. All rejections are counted, with at most one log entry every 30 seconds per middleware, provider and reason.

## License

[Apache License 2.0](LICENSE) (`Apache-2.0`)

---

See `README.fr.md` for the French version.
