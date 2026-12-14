# LibreDesk · LiveKit installeren en beheren

LibreDesk beheert chat, lidmaatschap en oproepstatus. LiveKit verzorgt audio, video en schermdeling. Begin met één LibreDesk-replica en één LiveKit-node. Plan een onderhoudsvenster voor herstarts van de mediaserver. Een actieve kamer blijft gebonden aan de node die haar beheert.

## DNS, TLS en poorten

Vervang `desk.example.org`, `rtc.example.org`, `turn.example.org` en de voorbeeldadressen door je eigen waarden. Deze voorbeelden gebruiken IPv4. Publiceer alleen een AAAA-record als je ook IPv6-connectiviteit en de ICE-advertenties hebt getest. Gebruik een publiek vertrouwde certificaatketen voor HTTPS en TURN/TLS.

| Bestemming | Poort | Route |
|---|---|---|
| `desk.example.org` | TCP 443 | HTTPS en LibreDesk-WebSockets via Caddy of de bestaande Ingress. |
| `rtc.example.org` | TCP 443 | WSS naar LiveKit `/rtc` via dezelfde HTTPS-ingang. |
| Media-IP | UDP 7882 | Rechtstreeks naar LiveKit ICE met UDP-multiplexing. |
| Media-IP | TCP 7881 | Rechtstreeks naar LiveKit ICE/TCP. |
| Media-IP | UDP 3478 | Rechtstreeks naar ingebouwde TURN/UDP. |
| `turn.example.org` | TCP 443 | Rechtstreeks naar TURN/TLS op het media-IP. LiveKit leest daar het TURN-certificaat. |
| LiveKit intern | TCP 7880 | RoomService vanaf LibreDesk en signalering vanaf de proxy. Beperk dit op de hostfirewall tot de betrokken interne bronnen. |

Gebruik een apart publiek adres voor de HTTPS-ingang en het media-IP. `rtc.example.org` wijst naar de HTTPS-ingang en `turn.example.org` naar het media-IP. Stuur de mediapoorten op dezelfde poortnummers door als de mediaworker achter NAT staat en behoud het bronadres. Stel `rtc.node_ip` in op het publieke media-IP. Gebruik voor TURN rechtstreekse routering of een L4-doorsturing die het bronadres bewaart. Voor clients op hetzelfde LAN moeten de DNS- en NAT-regels de geadverteerde media-adressen bereikbaar maken. [LiveKit-poorten](https://docs.livekit.io/transport/self-hosting/ports-firewall/) · [LiveKit TLS en TURN](https://docs.livekit.io/transport/self-hosting/deployment/)

LibreDesk gebruikt intern een HTTP- of HTTPS-URL voor RoomService. De browser ontvangt een aparte `wss://`-URL. De applicatie staat `ws://` toe voor een lokale test op `localhost` of een loopback-IP. LiveKit heeft `room.auto_create: false`. LibreDesk maakt kamers aan en levert kortlevende toegangstokens voor individuele deelnemers. [LiveKit-kamerbeheer](https://docs.livekit.io/intro/basics/rooms-participants-tracks/rooms/)

## Docker Compose op Linux

Gebruik de overlay met `docker-compose.yml` van de fork. De overlay verwacht native Linux-hostnetwerk en Docker Compose 2.24.4 of hoger voor `!override`. Gebruik Docker Engine 28 of hoger voor de loopbackpublicaties van deze opstelling. Poort 9000 blijft bereikbaar voor de hostproxy via loopback. LiveKit gebruikt een eigen Redis op loopbackpoort 6380. [Compose samenvoegen](https://docs.docker.com/reference/compose-file/merge/#replace-value) · [Docker-poortpublicaties](https://docs.docker.com/engine/network/port-publishing/)

1. Bouw de fork op Linux met `make build` en vervolgens bijvoorbeeld `docker build -t libredesk-fork:calls .`. Gebruik voor een release een eigen image met vastgelegde digest. Bij een nieuwe installatie kopieer je `config.sample.toml` naar `config.toml` en configureer je wachtwoorden, de LibreDesk-encryptiesleutel en uploads. Bij een bestaande installatie gebruik je de huidige configuratie, `.env`, Compose-projectnaam en volumes.
2. Maak buiten de checkout een configuratiemap aan. Kopieer `deploy/calls/livekit.compose.example.yaml` naar `livekit.yaml` in die map en pas de domeinen en IP-adressen aan. Zet het TURN-certificaat met volledige keten in `tls/tls.crt` en de privésleutel in `tls/tls.key`. Stel voor `turn.bind_addresses` het adres in waarop LiveKit op de Linux-host moet luisteren.
3. Genereer één LiveKit-sleutelpaar voor deze installatie. Het YAML-bestand is een mapping van API-sleutel naar geheim. Gebruik dezelfde waarden in de LibreDesk-omgeving. Maak bij een upgrade gebruik van het bestaande sleutelpaar.

   ```sh
   export LIVEKIT_CONFIG_DIR=/srv/libredesk-calls
   umask 077
   install -d -m 700 "$LIVEKIT_CONFIG_DIR/tls"
   (
     set -euC
     test ! -e "$LIVEKIT_CONFIG_DIR/keys.yaml"
     test ! -e "$LIVEKIT_CONFIG_DIR/libredesk.env"
     calls_key="LD$(openssl rand -hex 12)"
     calls_secret="$(openssl rand -hex 32)"
     printf '"%s": "%s"\n' "$calls_key" "$calls_secret" > "$LIVEKIT_CONFIG_DIR/keys.yaml"
     printf 'LIBREDESK_CALLS__API_KEY=%s\nLIBREDESK_CALLS__API_SECRET=%s\n' \
       "$calls_key" "$calls_secret" > "$LIVEKIT_CONFIG_DIR/libredesk.env"
   )
   ```

4. Voeg de volgende instellingen toe aan `.env` in de checkout. Gebruik `LIBREDESK_CALLS__GUESTS=true` als je ticketgesprekken met klanten via de widget wilt toestaan.

   ```dotenv
   LIBREDESK_IMAGE=libredesk-fork:calls
   LIBREDESK_CALLS__PUBLIC_URL=wss://rtc.example.org
   LIBREDESK_COLLABORATION__ENABLED=true
   LIBREDESK_CALLS__ENABLED=true
   LIBREDESK_CALLS__GUESTS=false
   ```

5. Gebruik `Caddyfile.example` als uitgangspunt als Caddy op de host draait. Pas het webadres in beide `bind`-regels aan. Laat Caddy de certificaten voor `desk` en `rtc` afgeven of verwijs naar je bestaande certificaten. Laat jouw proxy `X-Client-IP` overschrijven wanneer LibreDesk deze header vertrouwt. Beperk TCP 7880 tot loopback en de bronnen die intern RoomService nodig hebben. De Compose-app gebruikt `host.docker.internal`, dat naar de Linux-hostgateway verwijst. Zorg dat het verkeer vanaf de LibreDesk-bridgenetwerkbron naar die gateway op TCP 7880 door de firewall komt. Bescherm de host ook tegen externe toegang tot database- en Redis-poorten.
6. Valideer de samengestelde configuratie en start de afhankelijkheden. De standaardapplicatieopdracht draait achtereenvolgens idempotente installatie, upgrade en de server.

   ```sh
   dc() {
     docker compose --env-file .env --env-file "$LIVEKIT_CONFIG_DIR/libredesk.env" \
       -f docker-compose.yml -f deploy/calls/compose.yml "$@"
   }
   dc config --quiet
   dc up -d --wait db redis livekit
   curl --retry 15 --retry-all-errors --retry-delay 2 -fsS http://127.0.0.1:7880/
   dc up -d app
   dc logs --tail=80 app livekit
   curl --retry 15 --retry-all-errors --retry-delay 2 -fsS https://desk.example.org/health
   ```

   Stel op een nieuw systeem zo nodig het wachtwoord in met `dc exec app ./libredesk --set-system-user-password --config /libredesk/config.toml` en meld je aan als `System`.

Voor een lokale Linux-test maak je een kopie van het LiveKit-configuratiebestand met `rtc.node_ip: "127.0.0.1"`, `use_external_ip: false` en `turn.enabled: false`. Gebruik `LIBREDESK_CALLS__PUBLIC_URL=ws://127.0.0.1:7880` en open LibreDesk op `http://127.0.0.1:9000`. Zet `app.server.disable_secure_cookies=true` uitsluitend in die lokale testconfiguratie. De lokaal gemounte TLS-map mag in dat geval leeg zijn.

## RKE2 met één mediaworker

Gebruik [rke2-livekit.yaml](rke2-livekit.yaml) en [rke2-ingress.example.yaml](rke2-ingress.example.yaml) naast je bestaande LibreDesk-deployment. Het voorbeeld gebruikt de namespace `libredesk-media`, een eigen private Redis-service `livekit-redis.libredesk-media.svc.cluster.local:6379` en een bestaande LibreDesk-service. Pas de DNS-naam aan als jouw cluster een ander domein gebruikt. De namespace moet volgens je clusterbeleid een pod met `hostNetwork` en de capability `NET_BIND_SERVICE` toelaten. Reserveer de mediaworker voor de getoonde mediapoorten en controleer vooral dat er geen Ingress-listener of ServiceLB voor HTTPS op TCP 443 van die worker draait. De voorbeeld-Ingress gaat uit van Traefik. Controleer `kubectl get ingressclass` en vul de klasse in die jouw cluster gebruikt. [LiveKit op Kubernetes](https://docs.livekit.io/transport/self-hosting/kubernetes/) · [RKE2 Ingress](https://docs.rke2.io/networking/networking_services)

1. Maak de media-namespace aan en label één worker met een publiek bereikbaar media-IP of een vaste DNAT-route. Zet het publieke IPv4-adres, het TURN-domein, privé-Redis en eventuele afwijkende namen in de manifests. Richt privé-Redis vóór LiveKit in. Als Redis-authenticatie nodig is, bewaar `livekit.yaml` met de Redis-credentials als Secret en vervang de `configMap`-bron van het `config`-volume door die Secret. Houd de RoomService-poort 7880 bereikbaar voor Ingress, LibreDesk en de lokale kubeletprobe. Gebruik hostfirewallregels voor de `hostNetwork`-pod.
2. Maak Secrets voor de LiveKit-sleutels en de twee certificaten. Gebruik `keys.yaml` en `libredesk.env` uit de sleutelgeneratiestap. Vervang `MEDIA_WORKER`, de certificaatpaden en zo nodig de LibreDesk-namespace. De `libredesk.env` die je aan Kubernetes doorgeeft bevat alleen de twee LiveKit-sleutelvariabelen.

   ```sh
   kubectl create namespace libredesk-media
   kubectl label node MEDIA_WORKER calls.libredesk.io/media=true
   kubectl -n libredesk-media create secret generic livekit-keys \
     --from-file=keys.yaml="$LIVEKIT_CONFIG_DIR/keys.yaml"
   kubectl -n libredesk-media create secret tls livekit-turn-tls \
     --cert=/path/to/turn-fullchain.pem --key=/path/to/turn-key.pem
   kubectl -n libredesk-media create secret tls livekit-signal-tls \
     --cert=/path/to/rtc-fullchain.pem --key=/path/to/rtc-key.pem
   kubectl -n libredesk create secret generic livekit-provider \
     --from-env-file="$LIVEKIT_CONFIG_DIR/libredesk.env"
   kubectl apply -f deploy/calls/rke2-livekit.yaml -f deploy/calls/rke2-ingress.example.yaml
   kubectl -n libredesk-media rollout status deployment/livekit
   ```

3. Zorg dat de bestaande LibreDesk-release eerst het schema bijwerkt met `./libredesk --upgrade --yes --config /libredesk/config.toml` in één migratiejob of via het bestaande installatieproces. Gebruik op een lege database eerst `./libredesk --install --idempotent-install --yes --config /libredesk/config.toml`. Gebruik voor zowel de migratie als de applicatie de release-image van je fork. Koppel de instellingen hieronder aan de bestaande LibreDesk-container en voer de app-rollout uit.

   ```yaml
   envFrom:
     - secretRef:
         name: livekit-provider
   env:
     - name: LIBREDESK_COLLABORATION__ENABLED
       value: "true"
     - name: LIBREDESK_CALLS__ENABLED
       value: "true"
     - name: LIBREDESK_CALLS__GUESTS
       value: "false"
     - name: LIBREDESK_CALLS__SERVICE_URL
       value: http://livekit.libredesk-media.svc.cluster.local:7880
     - name: LIBREDESK_CALLS__PUBLIC_URL
       value: wss://rtc.example.org
   ```

4. Voer de browsercontrole uit nadat `deployment/livekit` klaar is. DNS of TLS op het Ingress-domein zegt alleen iets over de signalering. Test directe media en TURN afzonderlijk.

### Optionele LiveKit-webhook

Activeer het uitgecommentarieerde `webhook`-blok in de LiveKit-configuratie en vul dezelfde API-sleutel in als bij LibreDesk. Gebruik een interne URL voor `POST /api/v1/integrations/livekit/events`. Laat de `Authorization`-header en de requestbody intact. LibreDesk valideert beide en controleert de status ook periodiek via RoomService. Voor een RKE2-ConfigMap- of Secret-wijziging herstart je de LiveKit-pod nadat de lopende gesprekken zijn afgerond. [LiveKit-webhooks](https://docs.livekit.io/intro/basics/rooms-participants-tracks/webhooks-events/)

## Upgrade en terugrol

1. Leg de huidige image-digests, configuratie en volumes vast. Laat lopende oproepen afronden en pauzeer appverkeer voor een consistente back-up. Maak een PostgreSQL-back-up en een kopie van uploads, configuratie en encryptiesleutel. Voor Compose kun je de database exporteren met `dc exec -T db sh -c 'pg_dump -Fc -U "$POSTGRES_USER" "$POSTGRES_DB"' > /veilig/pad/libredesk.dump`. Controleer dat de dump herstelbaar is in een aparte database. Bescherm ook de LiveKit-sleutels en TURN-certificaatsleutel.
2. Start de nieuwe app-image pas nadat de migratie is gelukt. Compose doet dit standaard binnen de startopdracht. Bewaar in RKE2 de migratiejob en app-rollout als aparte fasen. Controleer na de rollout `/health`, een bestaande ticketweergave en de chat- en belstromen hieronder. Controleer bij een LiveKit-upgrade de [release notes](https://github.com/livekit/livekit/releases) en herhaal beide netwerktests.
3. Bij een mediastoring kun je `LIBREDESK_CALLS__ENABLED=false` zetten en de app opnieuw uitrollen. Zet zo nodig ook `LIBREDESK_CALLS__GUESTS=false`. Chats blijven beschikbaar met `LIBREDESK_COLLABORATION__ENABLED=true`. Laat deelnemers eerst ophangen als LiveKit nog bereikbaar is. Voor volledige feature-terugrol zet je ook `LIBREDESK_COLLABORATION__ENABLED=false`. De featurevlaggen wissen geen gegevens.
4. Gebruik bij een binaire terugrol de vorige image met deze database uitsluitend als die combinatie vooraf op een kopie is getest. Zo nodig herstel je de back-up naar een aparte database en verifieer je die met de vorige image vóór omschakeling. Bij die omschakeling ontbreken gegevens die sinds de back-up zijn geschreven. Bewaar de huidige database voor herstel van die gegevens. Laat volumes en chat- en oproeptabellen bij terugrol met featurevlaggen staan.

## Controle en dagelijks beheer

- Controleer de LiveKit-startlog en bereikbaarheid van de interne endpoint. Controleer extern het TURN/TLS-certificaat met `openssl s_client -connect turn.example.org:443 -servername turn.example.org -verify_hostname turn.example.org -verify_return_error </dev/null`. Dit controleert de TLS-handshake. Verifieer daadwerkelijk mediaverkeer met de volgende stappen.
- Test met twee medewerkers een privébericht en een audiogesprek. Laat drie medewerkers vanuit dezelfde groepschat een videogesprek voeren, laat de derde later deelnemen, test schermdelen en open tijdens het gesprek een ticket. Controleer in de browserdiagnostiek dat audio en video in beide richtingen lopen en dat de oproep na beëindigen in de geschiedenis staat.
- Herhaal met een deelnemer op een testnetwerk dat uitgaand UDP en TCP 7881 blokkeert maar TCP 443 toelaat. Controleer in `chrome://webrtc-internals` of `about:webrtc` dat de geselecteerde ICE-route `relay` via TURN/TLS gebruikt en dat er mediapakketten blijven lopen. Test een ticketuitnodiging via de widget als gastgesprekken aanstaan.
- Onderzoek bij signalering zonder media eerst het geadverteerde media-IP, het geselecteerde ICE-paar en de inkomende mediapoorten. Bij `media_unavailable` controleer je de interne RoomService-URL, LiveKit/Redis en de sleutels. Volg CPU, netwerkdoorvoer, packet loss, TURN-gebruik en de certificaatvervaldatum. Voorkom dat proxylogs queryparameters of `Authorization` opslaan. LiveKit-clients kunnen een toegangstoken in de querystring van de WebSocket meesturen.
- Vernieuw het HTTPS- en TURN-certificaat op tijd. Laat LiveKit het vernieuwde TURN-bestand inladen met een geplande herstart en controleer de publieke handshake. Roteer de API-sleutels in een onderhoudsvenster. Voeg het nieuwe paar eerst toe aan LiveKit, verander daarna de app en de optionele webhook naar het nieuwe paar, verifieer een nieuwe oproep en verwijder het oude paar.

De gebruikte LiveKit-versie is [v1.14.0](https://github.com/livekit/livekit/releases/tag/v1.14.0). De Compose- en RKE2-voorbeelden gebruiken dezelfde [multiarch-image](https://hub.docker.com/r/livekit/livekit-server/tags).
