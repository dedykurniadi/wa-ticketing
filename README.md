# WA Ticketing

Shared inbox WhatsApp (grup/WAG dan personal) dengan tiket per pesan, kolaborasi multi-agent, dan eskalasi ke tim NOC. Dibangun di atas Evolution API.

## Tujuan

1. **Pesan → tiket**: agent menandai pesan aktual jadi tiket; tiket menyimpan `wa_message_id` asli sebagai `origin_message_id`.
2. **Multi-agent**: beberapa agent bisa bekerja di satu tiket/chat (owner + collaborator), dengan catatan internal.
3. **Fokus WAG dan personal chat.**
4. **Eskalasi**: tiket pengaduan bisa dieskalasi ke tiket troubleshoot NOC (parent/child, status terlihat dari tiket asal).
5. **Filter per tanggal**: lihat chat satu customer pada tanggal/rentang tertentu (zona Asia/Jakarta), hasilnya bisa dikirim ke AI untuk dianalisa.

## Stack

- Go + Postgres (tanpa Redis di tahap awal)
- Evolution API sebagai gateway WhatsApp (webhook masuk, REST keluar)
- Realtime ke UI: WebSocket (RFC 6455 stdlib, tanpa dependensi tambahan)
- Frontend: HTML + JS statis tanpa build step, ditanam di binary (`web/`)

## Arsitektur singkat

```
WhatsApp <-> Evolution API --webhook--> [ gateway adapter ] -> [ store (Postgres) ]
                      ^                                              |
                      +------ kirim balasan <---- [ API + WebSocket ] <-> UI agent
```

Semua akses ke Evolution lewat satu paket adapter (`internal/gateway`) supaya bisa diganti (WAHA/Baileys) tanpa mengubah logika lain.

## Struktur repo (target)

```
cmd/server/            entrypoint
internal/gateway/      interface + implementasi evolution/
internal/store/        akses Postgres (query, transaksi)
internal/ticket/       logika tiket, eskalasi
internal/api/          HTTP + WebSocket handler
internal/auth/         login & role agent
migrations/            SQL migration (berurutan)
web/                   frontend
docs/                  ERD, kontrak API (openapi.yaml), catatan keputusan
```

## Skema inti (draft)

- `agents` (id, username, name, role: cs/noc/admin, password_hash, active), `sessions` (token_hash, agent_id, expires_at)
- `chats` (id, jid, tipe: group/personal, nama, deskripsi, owner_jid, member_count, announce, ...), `contacts` (jid, phone, name, push_name), `group_members` (chat_id, member_jid, role)
- `messages` (id, chat_id, wa_message_id, from_me, sender_jid, sender_name, msg_type, body, sent_at timestamptz, raw jsonb, agent_id; **UNIQUE (chat_id, wa_message_id)**)
- `tickets` (id, nomor, chat_id, origin_message_id, tipe: pengaduan/troubleshoot, status, prioritas, parent_ticket_id)
- `ticket_messages` (ticket_id, message_id)
- `ticket_agents` (ticket_id, agent_id, peran: owner/collaborator)
- `ticket_notes` (id, ticket_id, agent_id, isi, waktu)
- `escalations` (from_ticket_id, to_ticket_id, alasan, waktu)

Index wajib: `messages(chat_id, sent_at)`, unique `messages(chat_id, wa_message_id)`.
Simpan waktu UTC; filter tanggal selalu dikonversi dari `Asia/Jakarta`.

## Rancangan kerja tahap awal

### Fase 0: Fondasi (1-2 hari)
- [x] Repo, `go mod`, struktur folder, `docker-compose` (postgres saja; Evolution memakai yang sudah berjalan)
- [x] Config via env, logging, migration runner
- [ ] **Riset**: seberapa banyak history yang bisa ditarik Evolution (sync history, WAG vs personal), catat di `docs/evolution-history.md`

### Fase 1: Ingest pesan (3-4 hari)
- [x] Interface `gateway` + implementasi Evolution (terima webhook, kirim pesan)
- [x] Verifikasi webhook (secret/apikey), respons cepat, proses idempoten
- [x] Simpan `chats` dan `messages` (WAG + personal), idempoten
- [ ] Media: simpan metadata dulu, unduh lazy (belum perlu di fase ini)
- **Selesai jika**: pesan masuk/keluar dari WAG dan personal tersimpan tanpa duplikat.

### Fase 2: API + inbox + filter tanggal (1 minggu)
- [x] Login agent (cookie sesi, password pbkdf2), CLI `agent-add` / `agent-passwd`
- [x] `GET /api/chats`, `GET /api/chats/{id}/messages?from=&to=&before=&after=` (lihat `docs/api.md`)
- [x] Kirim balasan lewat gateway
- [x] Pesan baru realtime (WebSocket)
- [x] Nama grup diambil dari Evolution
- [x] UI: daftar chat, panel pesan, date picker + tombol cepat, "Salin untuk AI"

### Fase 2b: Kontak dan detail grup
- [x] Sinkron semua grup + anggota + kontak dari Evolution (otomatis, berkala, dan lewat event webhook)
- [x] `GET /api/chats/{id}` (detail grup + anggota), `GET /api/contacts`, `POST/GET /api/sync`
- [x] UI: tab Kontak, panel Info grup (anggota, peran), tombol Sinkron; nama pengirim memakai nama kontak
- [ ] Verifikasi dengan payload Evolution asli (peserta `@lid`, kontak)
- **Selesai jika**: agent bisa melihat chat customer pada tanggal tertentu dan membalas.

### Fase 2c: Lampiran, foto profil, UI ala WhatsApp Web (selesai)
Foto profil kontak/grup di DB, kirim dan terima lampiran (metadata di DB, berkas di `MEDIA_DIR`),
tampilan mengikuti WhatsApp Web (tema terang/gelap, gelembung, avatar, lightbox, tempel/seret berkas).
Kompatibilitas DB dengan WhatsApp Android sengaja ditunda.

### Fase 3: Tiket dari pesan (selesai) (4-5 hari)
- [ ] `POST /messages/{id}/ticket` → tiket dengan `origin_message_id`
- [ ] Nomor tiket otomatis, status, prioritas
- [ ] Badge tiket di pesan, lampirkan pesan lain ke tiket
- **Selesai jika**: dari satu pesan bisa dibuat tiket dan terlihat di UI.

### Fase 4: Alur tiket, eskalasi NOC, chat privat (selesai)
Status open -> in_progress -> eskalasi NOC -> resolved -> closed dengan aturan transisi di server, catatan pengecekan
dasar wajib saat eskalasi, riwayat kejadian, penanggung jawab + kolaborator, peran NOC sebagai observer, dan chat
privat helpdesk-NOC di dalam tiket.

### Fase 5: Layanan pelanggan (selesai)
Pelanggan + layanan (ID layanan/sirkuit, jenis, bandwidth, lokasi, IP, perangkat, PIC, catatan). Input manual atau
impor CSV (periksa dulu / dry-run, laporan galat per baris). Chat (grup/personal) ditautkan ke satu atau banyak
layanan; header chat menampilkan chip layanan; chat dan tiket bisa dicari dengan nama pelanggan atau ID layanan.
Saat membuat tiket, layanan chat terpilih otomatis bila hanya ada satu; NOC melihat kartu layanan di tiket eskalasi.

### Fase 6: Reporting (selesai)
Tab "Laporan" (helpdesk/admin): periode (zona Asia/Jakarta) dengan tombol cepat, jumlah tiket per hari/status/prioritas/
kategori/pelanggan/layanan, respons pertama dan waktu selesai (rata-rata, median, P90, dari `ticket_events`), beban
per agen dan NOC (dibuat, ditangani, diselesaikan, eskalasi, chat privat), dan ekspor CSV tiket per periode.

### Fase 7: Import history + Analisa AI (selesai)
- `server import-wa`: impor history dari backup WhatsApp Android `msgstore.db.crypt15` dengan kunci 64 hex
  (dekripsi di Go, diuji cocok dengan wa-crypt-tools). Pesan yang sudah ada dibiarkan (aman diulang). Hanya teks;
  lampiran media lama tidak ikut. Lihat `docs/import-wa-backup.md`.
- Tombol **AI** di header chat: analisa percakapan sesuai filter tanggal lewat gateway AI (OpenAI-compatible).
  Atur `AI_BASE_URL` (mis. `https://ai.zytroapi.my.id/v1`), `AI_API_KEY`, `AI_MODEL` di `.env`; kosong = tombol tersembunyi.

### Setelah tahap awal (belum dikerjakan)
- Multi-agent per tiket + catatan internal
- Eskalasi ke tiket NOC (parent/child)
- SLA/penanda telat, notifikasi di luar app, layar admin agen/kategori

## Panduan kerja untuk multi-agent AI

### Aturan umum (semua agent)
1. Baca README ini dan `docs/` sebelum mulai. Jangan mengubah keputusan stack tanpa persetujuan.
2. **Jangan menulis kode atau membuat file besar sebelum rencana disetujui pemilik proyek.** Ajukan rencana singkat dulu.
3. Satu agent hanya mengubah folder miliknya (lihat tabel). Perubahan lintas folder diajukan lewat kontrak (`docs/`).
4. Perubahan skema hanya lewat file baru di `migrations/` (jangan edit migration lama).
5. Jawaban dan komentar singkat. Commit kecil dengan pesan jelas.
6. Selesai berarti ada bukti: test lulus atau langkah verifikasi manual tertulis.

### Pembagian peran

| Agent | Milik folder | Tugas |
|---|---|---|
| **Backend/Ingest** | `internal/gateway`, `internal/api`, `cmd/` | Webhook Evolution, API, WebSocket |
| **Database** | `migrations/`, `internal/store` | Skema, index, query, performa |
| **Tiket** | `internal/ticket`, `internal/auth` | Logika tiket, role, (nanti) eskalasi |
| **Frontend** | `web/` | UI inbox, filter tanggal, tiket |
| **QA/Review** | `docs/`, tes | Review diff, tes, cek idempotensi dan zona waktu |

### Kontrak antar agent
- API didefinisikan di `docs/openapi.yaml` sebelum diimplementasi.
- Skema didefinisikan di `docs/erd.md` dan migration; Backend memakai `internal/store`, tidak menulis SQL liar di handler.

### Contoh prompt pembuka per agent
> Kamu agent **Database** proyek WA Ticketing. Baca README.md. Kerjakan Fase 1: usulkan migration untuk `chats` dan `messages` (index + unique `wa_message_id`). Tampilkan rencana dulu, jangan tulis file sebelum saya setuju.

> Kamu agent **Backend/Ingest**. Baca README.md dan `docs/openapi.yaml`. Rancang interface `gateway` dan handler webhook Evolution yang idempoten. Ajukan rencana dulu.

## Catatan risiko

- Evolution (Baileys) bersifat tidak resmi: gunakan nomor khusus, hindari broadcast massal, siapkan penanganan sesi logout/reconnect.
- Pesan edit/hapus, reaksi, dan media di WAG perlu penanganan khusus; jadwalkan setelah ingest dasar stabil.
- Data berisi percakapan pelanggan: batasi akses agent, backup Postgres rutin.
