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
- La lecture de XFF s’arrête au premier saut non autorisé ou invalide. Les en-têtes XFF multiples sont ignorés. Le relais identifié doit appartenir au CDN annoncé. `trustip` ajoute uniquement des plages CDN. Si l’adresse du visiteur est invalide, le plugin utilise le relais validé.
- Au démarrage, les listes CDN sont téléchargées en parallèle, même si `autoRefresh` est désactivé. Les requêtes directes continuent immédiatement. GeoLite2 ajoute `X-Country` dès que sa base est disponible.
- Avec `startupMode: allowAll` (par défaut), tout relais IPv4 ou IPv6 peut passer pendant le premier téléchargement de sa liste, pendant 10 secondes maximum. Le plugin retire les en-têtes CDN, utilise l’adresse du relais pour X-Real-IP et XFF et indique `Trusted=no` et `Provider=unknown`. Les CIDR explicites de `trustip` restent vérifiés. Pour les sites réservés à un CDN, filtrer aussi les accès à l’origine.
- Avec `startupMode: denyAll`, les requêtes CDN non vérifiables reçoivent immédiatement un HTTP 503. Le trafic direct et les relais autorisés par `trustip` restent acceptés dans les deux modes.
- La fenêtre se ferme dès la première réussite ou erreur. Les nouvelles tentatives et les rechargements de routeur ne la rouvrent pas.
- Avec `autoRefresh`, chaque source conserve sa dernière version valide et réessaie après échec avec un délai croissant de 5 s à 5 min, majoré de 0 à 25 %. L’intervalle normal doit être d’au moins 1 s et de moins de 90 jours. Une baisse de plus de 50 % du nombre de plages bloque le remplacement. Une liste vieille de 90 jours devient inutilisable.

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
          geoLite2LicenseKey: ""       # optionnel: clé MaxMind
          geoLite2DownloadURL: ""      # optionnel: endpoint de téléchargement compatible MaxMind
          trustip:                     # (optionnel) CIDRs custom par provider
            cloudflare:
              - "203.0.113.0/24"
            cloudfront:
              - "198.51.100.0/24"
          debug: false
```

### Headers ajoutés / réécrits
- `X-Real-IP` : IP client validée.
- `X-Forwarded-For` : IP client sélectionnée.
- `X-Realip-Fixer-Trusted` : `yes` ou `no`.
- `X-Realip-Fixer-Provider` : `cloudflare`, `cloudfront`, `direct`, `unknown`.
- `X-Country` : code ISO pays MaxMind GeoLite2 Country pour l’IP client validée, quand disponible.

### Codes de réponse
- 410 Gone si le relais ne correspond pas au CDN annoncé.
- 503 Service Unavailable si les plages du CDN sont indisponibles ou expirées après la fenêtre applicable et qu’aucun CIDR explicite ne correspond.

## Exemple Traefik local (extrait)
Static (`traefik-test/traefik.yml`) pour activer le plugin local :
```yaml
experimental:
  localPlugins:
    xrealip-fixer:
      moduleName: github.com/ski-company/traefik-xrealip-fixer
```
Dynamic (`traefik-test/dynamic.yml`) :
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

## Dev / bench local
- `docker compose -f docker-compose-test.yml up -d` (Traefik + whoami1 + whoami2 + plugin monté).
- k6 (profil `bench`) :  
  `docker compose -f docker-compose-test.yml --profile bench run --rm k6`  
  Le script exécute des stages de charge fixes (warm-up → pic 200 VUs). Env optionnelles : `TARGET_URL=http://traefik/`, `XFF="203.0.113.10, 10.0.0.1"`.

## Champs de configuration (struct `Config`)
- `trustip` : map provider → CIDRs additionnelles.
- `startupMode` (string) — `allowAll` / `denyAll`.
- `autoRefresh` (bool), `refreshInterval` (durée Go).
- `directDepth` (int), `trustedProxies` (CIDR[]) — limite et proxies autorisés pour XFF en direct et via CDN.
- `geoLite2LicenseKey` : clé MaxMind utilisée pour télécharger GeoLite2 Country.
- `geoLite2DownloadURL` : endpoint compatible MaxMind optionnel. Si vide, l’endpoint MaxMind par défaut est utilisé.
- `debug` (bool).

## Licence
MIT
