![Traefik XRealIP Fixer Banner](https://raw.githubusercontent.com/ski-company/traefik-xrealip-fixer/master/.assets/traefik-xrealip-fixer-logo.png)

# Traefik XRealIP Fixer

Middleware Traefik qui reconstruit l’IP client de façon fiable en fonction :
- des en-têtes Cloudflare (CF-Connecting-IP) et CloudFront (Cloudfront-Viewer-Address),
- du socket distant,
- d’un scan contrôlé de `X-Forwarded-For` depuis la fin (proche du dernier proxy).

Chaque requête est marquée via `X-Realip-Fixer-Trusted` (yes/no), `X-Realip-Fixer-Provider` (cloudflare/cloudfront/direct/unknown), et `X-Country` quand GeoLite2 Country peut résoudre l’IP validée. `X-Real-IP` / `X-Forwarded-For` sont réécrits pour les services en aval.

## Fonctionnement

- Sans proxy intermédiaire, conserver `directDepth: 0`. Le socket identifie le visiteur ou le relais CDN.
- Derrière un ALB, autoriser uniquement les proxies immédiats dans `forwardedHeaders.trustedIPs` de Traefik et dans `trustedProxies` du plugin. Chaque proxy doit ajouter son pair à droite de XFF (mode ALB `append`). Restreindre aussi l’accès réseau à ces proxies.
- Une profondeur positive sans `trustedProxies` empêche le chargement du middleware. Pour un ALB unique, conserver `directDepth: 1` et renseigner les CIDR réellement observés avant la mise à jour. Remplacer le réseau d’exemple ci-dessous.
- La lecture de XFF s’arrête au premier saut non autorisé ou invalide. Traefik peut fusionner plusieurs en-têtes XFF avant le passage dans le plugin. Si le plugin reçoit encore plusieurs valeurs distinctes, il ignore la chaîne. Le relais identifié doit appartenir au CDN annoncé. `trustip` ajoute uniquement des plages CDN.
- Si la chaîne XFF est absente, invalide ou se termine sur un proxy de confiance à la profondeur maximale, le dernier proxy identifié sert de repli avec `Trusted=no` et `Provider=unknown`. Dans ce cas, une requête avec un en-tête CDN reçoit un HTTP 410.
- [Cloudflare](https://developers.cloudflare.com/fundamentals/reference/http-headers/#cf-connecting-ip) doit fournir l’adresse IP du visiteur sans port dans `CF-Connecting-IP`.
- [CloudFront](https://docs.aws.amazon.com/AmazonCloudFront/latest/DeveloperGuide/adding-cloudfront-headers.html) doit fournir l’IP et le port source dans `CloudFront-Viewer-Address` via la politique de requête à l’origine. En IPv6, le dernier composant est le port, avec ou sans crochets autour de l’adresse. En XFF, une IPv6 avec port exige les crochets.
- Le plugin vérifie les relais CloudFront avec les plages IPv4 et IPv6 `CLOUDFRONT_ORIGIN_FACING` du [catalogue AWS](https://ip-ranges.amazonaws.com/ip-ranges.json).
- Le plugin retire les deux en-têtes CDN avant transmission. Les applications doivent lire `X-Real-IP` et vérifier `X-Realip-Fixer-Trusted`.
- Au démarrage, les listes CDN sont téléchargées en parallèle, même si `autoRefresh` est désactivé. Les requêtes directes continuent immédiatement. GeoLite2 ajoute `X-Country` dès que sa base est disponible.
- Avec `startupMode: allowAll` (par défaut), tout relais IPv4 ou IPv6 peut passer pendant le premier téléchargement de sa liste, dans la limite de 10 secondes. Le plugin retire les en-têtes CDN, utilise l’adresse du relais pour X-Real-IP et XFF et indique `Trusted=no` et `Provider=unknown`. Les CIDR explicites de `trustip` restent vérifiés. Pour les sites réservés à un CDN, filtrer aussi les accès à l’origine.
- Avec `startupMode: denyAll`, les requêtes CDN non vérifiables reçoivent immédiatement un HTTP 503. Le trafic direct et les relais autorisés par `trustip` restent acceptés dans les deux modes.
- La fenêtre se ferme dès la première réussite ou erreur. Les nouvelles tentatives et les rechargements de routeur ne la rouvrent pas.
- Avec `autoRefresh: false`, chaque source (CDN et GeoLite2 si activé) réessaie après un échec initial jusqu’au premier succès, sans rouvrir la fenêtre `allowAll`. Aucun rafraîchissement périodique n’est ensuite demandé par cette instance.
- Avec `autoRefresh`, chaque source conserve sa dernière version valide et réessaie après échec avec un délai croissant de 5 s à 5 min, majoré de 0 à 25 %. L’intervalle normal doit être d’au moins 1 s et de moins de 90 jours. Chaque liste valide remplace immédiatement la précédente, quel que soit le nombre de plages.
- Par défaut, GeoLite2 effectue un téléchargement initial par cache en mémoire. Si la réponse fournit une date `Last-Modified` valide, les mises à jour suivantes vérifient cette date avec `HEAD` et évitent le téléchargement si la base n’est pas plus récente. Sans date exploitable ou si le serveur ne prend pas en charge `HEAD` (405/501), le plugin utilise `GET`.
- En cas de HTTP 429 sur GeoLite2, le plugin attend au moins le délai `Retry-After` (secondes ou date HTTP), ou une heure sans délai positif valide. La dernière base valide reste disponible. Sans base, les requêtes continuent sans `X-Country`. Sans S3, un nouveau pod repart sans cache ni délai mémorisé.
- **Les listes CDN expirent 90 jours après leur dernière mise à jour réussie, même avec `autoRefresh: false`.** Si aucun autre middleware ne met à jour la liste partagée, les requêtes CDN concernées reçoivent alors une erreur HTTP 503, sauf pour les plages explicitement autorisées via `trustip`. Gardez `autoRefresh: true` (valeur par défaut) sur les instances de longue durée.

## Configuration du plugin (dynamic.yml)
```yaml
http:
  middlewares:
    xrealip-fixer:
      plugin:
        xrealip-fixer:
          startupMode: allowAll
          autoRefresh: true            # refresh périodique des CIDRs CF/CFN et de GeoLite2 Country
          refreshInterval: 30m         # durée Go, ex: "12h", "30m"
          directDepth: 1
          trustedProxies: ["192.0.2.0/24"]
          geoLite2S3: false
          geoLite2Enabled: false
          geoLite2DownloadURL: ""      # optionnel: endpoint de téléchargement compatible MaxMind
          trustip:                     # (optionnel) CIDRs custom par provider
            cloudflare:
              - "203.0.113.0/24"
            cloudfront:
              - "198.51.100.0/24"
          debug: false
```

### Clé MaxMind

Retirer la clé de licence du middleware et injecter `XREALIP_GEOLITE2_LICENSE_KEY` depuis un Secret dans le conteneur Traefik. Sans S3, utiliser `geoLite2Enabled: true` sur les middlewares concernés. Une clé manquante empêche leur initialisation. Pour un miroir HTTPS, définir aussi `XREALIP_GEOLITE2_DOWNLOAD_URL` sur le pod avec exactement la même URL que `geoLite2DownloadURL`.

### Cache S3 GeoLite2 facultatif

Activer `geoLite2S3: true` seul pour utiliser le serveur MaxMind officiel avec S3. Injecter les trois clés depuis un [Secret Kubernetes](https://kubernetes.io/docs/concepts/configuration/secret/) du namespace de Traefik, avec les noms `XREALIP_GEOLITE2_LICENSE_KEY`, `XREALIP_AWS_ACCESS_KEY_ID` et `XREALIP_AWS_SECRET_ACCESS_KEY`. Redémarrer les pods après rotation.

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

Utiliser un bucket privé dédié sans point dans son nom, un Secret et une paire de clés IAM distincts pour chaque environnement. Remplacer le bucket d’exemple et adapter la région. Accorder `s3:GetObject` et `s3:PutObject` uniquement sur `traefik/GeoLite2-Country.mmdb` et `traefik/refresh.json`, ainsi que `s3:ListBucket` sur ce bucket pour [distinguer une absence d’un refus d’accès](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html). Les plugins du même processus peuvent lire son environnement.

Au démarrage puis à chaque rafraîchissement, le plugin vérifie S3 en arrière-plan. Un verrou de cinq minutes par [écriture conditionnelle](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes.html) coordonne les téléchargements MaxMind. Les autres pods récupèrent la dernière base valide et le délai des 429 à leur prochaine synchronisation. Si S3 est indisponible, le plugin conserve sa base en mémoire ou sert sans `X-Country` et réessaie sans contacter MaxMind. Les requêtes des visiteurs utilisent uniquement la mémoire.

### Headers ajoutés / réécrits
- `X-Real-IP` : adresse sélectionnée. Pour identifier le visiteur, utiliser cette valeur uniquement si `X-Realip-Fixer-Trusted: yes`.
- `X-Forwarded-For` : le plugin remplace la chaîne par l’adresse sélectionnée. Par défaut, Traefik ajoute ensuite l’IP du pair immédiat. Par exemple, le service reçoit `203.0.113.1, 172.30.251.10` pour le visiteur `203.0.113.1` derrière le proxy `172.30.251.10`. En accès direct, la même IP peut apparaître deux fois.
- `X-Realip-Fixer-Trusted` : `yes` ou `no`.
- `X-Realip-Fixer-Provider` : `cloudflare`, `cloudfront`, `direct`, `unknown`.
- `X-Country` : code ISO pays MaxMind GeoLite2 Country pour l’IP client validée, quand disponible.

Pour conserver uniquement la valeur écrite par le plugin, [Traefik 3.7](https://doc.traefik.io/traefik/v3.7/reference/install-configuration/entrypoints/) propose `entryPoints.web.forwardedHeaders.notAppendXForwardedFor: true` dans la configuration statique. Ce réglage concerne toutes les routes du point d’entrée `web`, y compris celles sans ce middleware.

### Codes de réponse
- 410 Gone si les en-têtes CDN sont contradictoires ou dupliqués, si le relais est inconnu ou si l’adresse du visiteur fournie par un relais validé est incorrecte.
- 503 Service Unavailable si les plages du CDN sont indisponibles ou expirées après la fenêtre applicable et qu’aucun CIDR explicite ne correspond.

## Tests locaux

Le banc utilise la [configuration statique](traefik-test/traefik.yml) et les [routes et middlewares](traefik-test/dynamic.yml) de Traefik. `mage integration` utilise des relais fixes via `trustip` et fonctionne même si les listes CDN sont indisponibles. Le test de charge nécessite un accès HTTPS à Cloudflare et AWS. Avant les mesures, k6 vérifie que Traefik reconnaît un relais IPv4 et un relais IPv6 de chaque fournisseur.

Le test de charge compare trois routes vers le même service whoami. `baseline` contourne le plugin, `plugin` résout l’IP et `geoip` ajoute le pays. Un serveur Go sert une base MMDB synthétique en HTTPS, sans clé MaxMind. Le test attend `X-Country: FR` avant les mesures. Les rejets HTTP 410 sont vérifiés séparément par `mage integration`.

`mage benchmark` soustrait les p95 et p99 de `baseline` aux percentiles correspondants de `plugin` et `geoip`. Le test échoue si un écart dépasse 10 ms au p95 ou 25 ms au p99, ou si une mesure manque. Pour ajuster les seuils en millisecondes, lancer par exemple `MAX_OVERHEAD_P95_MS=5 MAX_OVERHEAD_P99_MS=15 mage benchmark`.

Les requêtes alternent sur le même banc. Le débit par route indique la charge partagée, pas la capacité maximale de chaque configuration. La base synthétique ne reproduit pas la taille de la base réelle.

```bash
go test -race ./...
go test -bench=BenchmarkServe -benchmem ./internal/ipfinder
docker compose -f docker-compose-test.yml up --build -d
docker compose -f docker-compose-test.yml --profile bench run --rm k6
docker compose -f docker-compose-test.yml down --volumes
```

## GitHub Actions et Mage

Installer Go, Docker Compose et les [outils de la CI](.github/workflows/ci.yml). Lancer `mage` pour reproduire les contrôles de chaque push et pull request. Mage vérifie le formatage avec gofmt, lance go vet, golangci-lint, les tests avec détection des accès concurrents et govulncheck, puis compile le plugin. `mage integration` envoie 60 requêtes k6 via Traefik 3.7.20 avec `notAppendXForwardedFor: true` et vérifie que les routes utilisant le plugin transmettent un seul en-tête `X-Forwarded-For` contenant uniquement l’IP du client.

Les tags et lancements manuels exécutent aussi `mage benchmark` pour les benchmarks Go et un test de charge de 80 s. Utiliser `mage -l` pour lister les cibles. Les deux tests Docker arrêtent le banc à la fin. Mage ne publie aucun port sur la machine hôte. Pour un lancement manuel avec Docker Compose, les variables `TEST_HTTP_PORT` et `TEST_DASHBOARD_PORT` permettent de changer les ports 80 et 8080.

## Champs de configuration (struct `Config`)
- `trustip` : map provider → CIDRs additionnelles.
- `startupMode` (string) — `allowAll` / `denyAll`.
- `autoRefresh` (bool), `refreshInterval` (durée Go).
- `directDepth` (int), `trustedProxies` (CIDR[]) — limite et proxies autorisés pour XFF en direct et via CDN.
- `geoLite2Enabled` active GeoLite2 sans S3. `geoLite2S3` active GeoLite2 avec S3. Les deux sont désactivés par défaut.
- `geoLite2DownloadURL` — URL HTTPS de confiance qui recevra la clé. Les redirections restent sur la même origine, sauf vers le stockage [officiel de MaxMind](https://dev.maxmind.com/geoip/updating-databases/). Limites de 128 Mio pour l’archive et la base, 160 Mio pour le flux décompressé. Le pays géographique est prioritaire, suivi du pays d’immatriculation et du pays représenté.
- `debug` ajoute les IP du pair et du relais aux rejets journalisés pour ce middleware. Le plugin compte tous les rejets et écrit au plus une ligne toutes les 30 secondes par middleware, fournisseur et motif.

## Licence

[Licence Apache 2.0](LICENSE) (`Apache-2.0`)
