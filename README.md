# Voice Server (Ludo / Party voice — alag Railway service)

Yeh service SIRF awaaz chalata hai: `wss://<host>/ws/room/<roomID>/listen` aur `/speak`.
Database (Firestore) se yeh baat nahi karta. User, room, mic seat, mute, kick ki sachchai
**Main server** ke `POST /api/voice/verify-user` se aati hai. Jawab kuch seconds (TTL) tak
memory cache mein rehta hai, taake har audio packet par Main ko request na jaye.

```
App ──wss──► Voice Server ──(cache miss par, TTL ke baad)──► Main Server /api/voice/verify-user
                  ▲                                                  │
                  └──── Main Server /internal/voice/events ◄─────────┘ (kick / mute / seat badla: turant)
```

## 1. Folder structure

```
voice-server/
├── go.mod              module + gorilla/websocket
├── main.go             HTTP routes, stats log
├── config.go           env variables padhna (PORT, API_SECRET, MAIN_SERVER_URL ...)
├── util.go             secret check, token/room ID, token bucket
├── mainclient.go       Main server ko verify request (X-API-Secret header)
├── cache.go            (room|account) -> verify result, TTL + invalidation
├── rooms.go            room registry, listener/speaker, fanout (frame queue, purana drop)
├── ws.go               /ws/room/<id>/listen|speak handlers, heartbeat
├── internal.go         Main -> Voice events (kick, invalidate, room_closed, voice_enabled)
├── Dockerfile          multi-stage build, chhota alpine image
├── railway.json        Railway build + health check (/health)
├── .env.example        saari env variables ki list
└── .gitignore
```

## 2. Protocol (app ke liye — Main jaisa hi, sirf host badla)

| Socket | URL | Kaam |
|---|---|---|
| LISTEN | `wss://<voice-host>/ws/room/<roomID>/listen?token=<auth_token>` | sirf sunna |
| SPEAK  | `wss://<voice-host>/ws/room/<roomID>/speak?token=<auth_token>`  | sirf bolna (seat wale ko) |

* LISTEN server→app: pehle `{"type":"listening"}`, phir binary `[1 byte seat/slot][2 byte seq][opus]`.
* SPEAK app→server: binary `[2 byte seq][opus]`. Server→app: `speaking_ready`, `no_seat`.
* Handshake errors: 401 token ghalat · 404 room nahi · 403 blocked/kick · 503 voice band / room full / Main busy.

## 3. Environment Variables

### Voice Server (is service mein)

| Variable | Zaroori? | Example | Kaam |
|---|---|---|---|
| `API_SECRET` | haan | `a9f3…` (64 hex) | Main server wali SAME value. Dono taraf check hota hai |
| `MAIN_SERVER_URL` | haan | `https://main-xyz.up.railway.app` | Main ka base URL, aakhir mein `/` nahi |
| `PORT` | Railway auto | `8080` | Railway khud deta hai, haath se na dein |
| `VERIFY_CACHE_TTL_MS` | nahi (default 5000) | `5000` | Verify cache kitni der taaza. Iske baad naya jawab background mein aata hai, awaaz nahi rukti |
| `VERIFY_TIMEOUT_MS` | nahi (default 1500) | `1500` | Main ka jawab ka wait |
| `MAX_LISTENERS_PER_ROOM` | nahi (default 300) | `300` | Room ka listener cap |
| `MAX_FRAMES_PER_SEC` | nahi (default 150) | `150` | Speaker ka frame rate limit |
| `GOMEMLIMIT` | sifarish | `400MiB` | 512 MB RAM ke andar rakhne ke liye |

Firebase / IMGBB ki koi variable is service ko NAHI chahiye.

### Main server (existing service) — naye variables

| Variable | Zaroori? | Example | Kaam |
|---|---|---|---|
| `API_SECRET` | haan (naya) | same value | `/api/voice/verify-user` ko protect karta hai |
| `VOICE_SERVER_URL` | haan (naya) | `https://voice-xyz.up.railway.app` | Main isko kick/seat events bhejta hai |

Purani voice-related variables (agar kisi ne rakhi hon) cleanup ke baad koi kaam nahi karengi.

### Secret kaise banayein
```
openssl rand -hex 32
```
Yeh value dono services mein same daalein. Badalne par dono ek saath update karein.

## 4. GitHub par push

```bash
cd voice-server
git init
go mod tidy            # go.sum bana dega (locally Go ho to)
git add .
git commit -m "voice server: initial"
git branch -M main
git remote add origin https://github.com/<you>/voice-server.git
git push -u origin main
```
Note: `go.sum` commit kar dein (locally `go mod tidy` chala kar). Agar nahi karte to Dockerfile
khud `go mod tidy` chala leta hai, par pehli build dheemi hogi.

## 5. Railway par deploy

1. Railway project kholo (jahan Main server hai) → **+ New → GitHub Repo → `voice-server`**.
2. **Variables** tab mein upar wali variables daalo (`API_SECRET`, `MAIN_SERVER_URL`, `GOMEMLIMIT` …).
3. **Settings → Networking → Generate Domain** — yeh `voice-xyz.up.railway.app` jaisa URL dega.
4. Deploy hone do. Browser mein `https://<voice-host>/health` kholo → `ok voice-server` dikhna chahiye.
5. Main server ki **Variables** mein `VOICE_SERVER_URL` = is domain ka `https://` URL daalo, aur `API_SECRET` add karo (Main redeploy hoga).

### Private networking (optional, behtar)
Dono services ek hi Railway project/environment mein hon to Main ka URL ho sakta hai:
`http://<main-service-name>.railway.internal:<main-port>`. Isse verify traffic public internet par nahi jata.
Agar shak ho to public `https://` URL hi use karein.

## 6. Test (curl)

```bash
# 1) Health
curl https://<voice-host>/health

# 2) Main ka verify endpoint (token apna login token dalen)
curl -s -X POST https://<main-host>/api/voice/verify-user \
  -H "X-API-Secret: $API_SECRET" -H "Content-Type: application/json" \
  -d '{"token":"<AUTH_TOKEN>","room_id":"ab12cd"}'
# Jawab: {"account_id":"...","room_exists":true,"room_type":"party","seat":3,"mic_on":true,...}

# 3) Event test (room cache clear)
curl -X POST https://<voice-host>/internal/voice/events \
  -H "X-API-Secret: $API_SECRET" -H "Content-Type: application/json" \
  -d '{"type":"room_changed","room_id":"ab12cd"}'
```

## 7. Cutover (purana voice Main se hatana)

1. **Phase A** — Voice Server deploy karo + Main mein verify endpoint & notifier add karo (MIGRATION.md). Purana voice abhi bhi Main par chalta hai.
2. **Phase B** — Android app mein voice ka base URL badlo: `wss://<main>/ws/room/...` → `wss://<voice-host>/ws/room/...`. Nayi APK release karo.
3. **Phase C** — jab zyada users nayi app par hon, Main se voice code hata do (MIGRATION.md ka section 3).

## 8. Known limits / notes

* Kick/mute/seat badalne par Main push event bhejta hai → lagbhag turant asar. Agar event kho jaye to bhi TTL (5 sec) ke baad Main ka jawab kick/mute dikha deta hai.
* Main down ho to naye connections nahi bante aur chalte speakers ke frames drop hote hain (fail-closed). Yeh jaan-boojh kar hai.
* Voice server stateless nahi hai (rooms memory mein hain) → **ek hi instance** rakhein. Dono (2 instance) pe scale karne se listeners alag ho jayenge.
* Awaaz store/record nahi hoti.
