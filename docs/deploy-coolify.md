# Deploy di Coolify + GHCR + Cloudflare Zero Trust

Panduan singkat deploy `wa-ticketing` bersama PostgreSQL dan Evolution API di Coolify, dengan HTTPS melalui Cloudflare Zero Trust Published App (`cloudflared`).

## 1. Image GHCR
Setiap push ke branch `main`, workflow [`.github/workflows/ghcr.yml`](../.github/workflows/ghcr.yml) otomatis menjalankan `go vet` + `go test`, lalu mem-build dan mem-push image ke:

```text
ghcr.io/dedykurniadi/wa-ticketing:latest
```

Jika repo GitHub bersifat **private**, atur paket GHCR agar dapat di-pull Coolify (atau tambahkan GitHub PAT dengan scope `read:packages` di menu **Registry** Coolify).

## 2. Service di Coolify (1 Project / 1 Network Docker)
Buat resource berikut di project/network Coolify yang sama:

1. **PostgreSQL 16** (Database bawaan Coolify atau `postgres:16-alpine` dengan volume permanen).
2. **Evolution API** (`v2.3.x` via `evoapicloud/evolution-api:v2.3.0`) dengan volume permanen untuk session/store.
3. **wa-ticketing** (Docker Image `ghcr.io/dedykurniadi/wa-ticketing:latest`):
   - **Port**: `8080`
   - **Persistent Storage**: mount volume ke `/data/media` (sesuai `MEDIA_DIR=/data/media`)
   - **Healthcheck**: sudah built-in di `Dockerfile` ke `GET /healthz`

### Environment Variables `wa-ticketing`
```env
APP_PORT=8080
APP_ENV=prod
APP_TIMEZONE=Asia/Jakarta
MEDIA_DIR=/data/media

# Ganti host dengan nama service PostgreSQL internal di Coolify
DATABASE_URL=postgres://USER:PASSWORD@POSTGRES_HOST:5432/wa_ticketing?sslmode=disable

# Pakai nama service Evolution internal di Docker network Coolify
EVOLUTION_BASE_URL=http://EVOLUTION_HOST:8080
EVOLUTION_API_KEY=ISI_API_KEY_EVOLUTION
EVOLUTION_INSTANCE=NAMA_INSTANCE

# Buat dengan: openssl rand -hex 32 (minimal 24 karakter pada APP_ENV=prod)
WEBHOOK_SECRET=ISI_SECRET_ACAK_MINIMAL_24_KARAKTER

# Ubah true bila siap mengirim pesan & read receipt ke WhatsApp
SEND_ENABLED=false
```

## 3. Webhook Evolution → `wa-ticketing` (Jalur Internal)
Agar webhook tidak terblokir Cloudflare Access, arahkan webhook Evolution lewat nama service internal Coolify:

- **URL**: `http://WA_TICKETING_HOST:8080/webhook/evolution`
- **Header**: `X-Webhook-Secret: <WEBHOOK_SECRET>`
- **Events**: `MESSAGES_UPSERT`, `MESSAGES_UPDATE`, `MESSAGES_DELETE`, `CHATS_UPDATE`, `SEND_MESSAGE`, `GROUPS_UPSERT`, `GROUP_UPDATE`, `GROUP_PARTICIPANTS_UPDATE`, `CONTACTS_UPSERT`, `CONTACTS_UPDATE`

## 4. Cloudflare Zero Trust (`Published App`)
1. Pastikan container `cloudflared` terhubung ke network Docker Coolify yang sama (atau arahkan ke port lokal yang aman jika di host yang sama).
2. Di **Zero Trust → Networks → Tunnels → Published application routes**:
   - **Public Hostname**: mis. `wa.domainanda.com`
   - **Service Type**: `HTTP`
   - **URL**: `WA_TICKETING_HOST:8080`
3. Jangan hapus/timpa `Host` header agar pemeriksaan `Origin` WebSocket (`/api/ws`) tetap cocok dengan `https://wa.domainanda.com`.
4. Di app kita otomatis mendapat `X-Forwarded-Proto: https`, cookie `Secure`, HSTS, dan siap untuk HTTPS / Passkey.

## 5. Buat Akun Admin Pertama
Setelah container `wa-ticketing` berjalan, buka **Terminal** container di Coolify lalu jalankan:

```sh
/app/server agent-add admin admin "Nama Admin"
```

Catat password acak yang ditampilkan di terminal untuk login pertama.
