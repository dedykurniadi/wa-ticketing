# API (Fase 2)

Semua endpoint `/api/*` kecuali `login` butuh cookie sesi `wa_session` (HttpOnly).
Request `POST` wajib `Content-Type: application/json`. Error: `{"error":"pesan"}`.
Tanggal selalu `YYYY-MM-DD` dalam zona waktu aplikasi (`APP_TIMEZONE`, default Asia/Jakarta),
`from` dan `to` sama-sama inklusif.

| Method | Path | Keterangan |
|---|---|---|
| POST | `/api/login` | `{username, password}` -> cookie sesi (30 hari). 8 kegagalan/10 menit per IP+username -> 429 |
| POST | `/api/logout` | hapus sesi |
| GET | `/api/me` | `{id, username, name, role, timezone}` |
| GET | `/api/chats?q=&limit=` | daftar chat, terbaru dulu, dengan pesan terakhir dan jumlah `unread`. `q` mencari nama/nomor/layanan |
| POST | `/api/chats/{id}/read` | `{up_to_id?}` tandai chat dibaca CS/admin; bila `read_receipt_mode=on_open` dan `SEND_ENABLED=true`, kirim centang biru ke WhatsApp (`403` untuk `noc`) |
| GET | `/api/settings` | pengaturan sistem `{unread_mode, read_receipt_mode}` (`cs`/`admin`) |
| PUT | `/api/settings` | ubah pengaturan (`unread_mode`: `shared\|per_agent`, `read_receipt_mode`: `on_reply\|on_open\|off`); khusus `admin` |
| GET | `/api/chats/{id}` | detail chat. Grup: deskripsi, pemilik, jumlah anggota, dibuat, admin-only, `members` (`jid, phone, name, role`, pemilik/admin dulu) |
| GET | `/api/contacts?q=&limit=&offset=` | kontak terurut nama; `q` mencari nama, nomor, JID |
| POST | `/api/sync` | mulai sinkron catch-up pesan terbaru + grup + anggota + kontak dari Evolution (latar belakang, 202) |
| GET | `/api/sync` | `{running, last_at, last_error, messages, groups, members, contacts, pictures}` |
| GET | `/api/chats/{id}/messages` | `?from=&to=&before=<id>&after=<id>&q=&limit=` (default 100, maks 500). `q` cari isi pesan/nama berkas. Hasil lama -> baru. Tanpa `after`: halaman terbaru, `has_more` = ada yang lebih lama. Dengan `after`: dari yang terlama setelah kursor, `has_more` = ada yang lebih baru |
| GET | `/api/messages/search` | `?q=&limit=` (default 50, maks 100) cari pesan di seluruh chat (khusus `cs`/`admin`), mengembalikan `messages` beserta info chat induknya |
| GET | `/api/chats/{id}/export` | `?from=&to=` teks polos `[tanggal jam] Pengirim: isi` untuk AI (maks 5000 pesan) |
| POST | `/api/chats/{id}/send` | `{text}` (maks 4000 karakter), dikirim lewat Evolution, tersimpan dengan `agent_id`. Ditolak `403` kecuali `SEND_ENABLED=true` |
| POST | `/api/chats/{id}/send-media` | multipart: `file` (maks 25 MB) + `caption`. **Wajib header `X-Requested-With: fetch`** (CSRF). Tipe ditentukan dari isi berkas. Dikirim lewat Evolution, berkas disimpan di `MEDIA_DIR`, metadata di tabel `media`. Ditolak `403` kecuali `SEND_ENABLED=true` |
| GET | `/api/messages/{id}` | satu pesan (untuk `noc`, hanya jika masuk jendela chat tiket eskalasi; 404 jika di luar jendela) |
| GET | `/api/media/{id}` | isi lampiran (`?thumb=1` untuk thumbnail gambar ringan); mendukung Range. Hanya gambar/video/audio/PDF yang tampil inline, selain itu dipaksa unduh; `nosniff` + CSP sandbox |
| GET | `/api/pictures/{jid}` | foto profil kontak/grup dari DB (ETag = sha256; 404 jika belum ada) |
| GET | `/api/ticket-categories` | daftar kategori aktif (Gangguan, Billing, Permintaan, Lainnya) |
| GET | `/api/tickets` | `?status=active\|open\|in_progress\|resolved\|closed&chat_id=&q=&limit=` (kosong = semua; `q` cari nomor/judul/nama chat) |
| POST | `/api/tickets` | `{chat_id, title (maks 200), description?, priority?, category_id?, message_ids[1..50]}`. Semua pesan harus milik chat itu (400 jika tidak). Nomor `T-<tahun>-<0001>` dibuat atomik per tahun (zona waktu aplikasi). 201 |
| GET | `/api/tickets/{id}` | detail + `messages` (pesan WhatsApp yang ditautkan, dengan media dan lencana tiket) + `start_message_id` & `end_message_id` |
| GET | `/api/tickets/{id}/chat` | chat WhatsApp dalam jendela tiket (`[start_message_id .. end_message_id]` atau s/d sekarang bila `end_message_id` kosong); mendukung `before`, `after`, `q`, `limit`; dapat dibaca `noc` untuk tiket yang dieskalasi |
| PATCH | `/api/tickets/{id}` | salah satu/lebih dari `title, priority, category_id` (0 = hapus kategori). Tercatat di riwayat. Status lewat endpoint di bawah |
| POST | `/api/tickets/{id}/status` | `{status, note?, end_message_id?}`. Hanya transisi sah (lihat Alur), selain itu 409. `escalated` wajib `note` min. 5 karakter dan menjadi pesan pertama chat privat. Menutup (`resolved`/`closed`) tiket yang pernah dieskalasi wajib `end_message_id` bila belum diset (`400` jika kosong/di bawah awal). Buka ulang (`in_progress`) mengosongkan `end_message_id` |
| POST | `/api/tickets/{id}/end-message` | `{end_message_id}` (atau `null` untuk membuka batas akhir lagi); khusus `cs`/`admin` |
| POST | `/api/tickets/{id}/assign` | `{assignee_id}` (null = kosongkan); harus helpdesk/admin aktif |
| POST / DELETE | `/api/tickets/{id}/collaborators[/{agent_id}]` | tambah `{agent_id}` / hapus kolaborator |
| GET | `/api/agents` | helpdesk + admin aktif (untuk assign) |
| GET | `/api/tickets/{id}/events` | riwayat kejadian (dibuat, status, eskalasi + catatan, assign, kolaborator, tautan pesan, ubah field) |
| GET / POST | `/api/tickets/{id}/thread` | chat privat helpdesk <-> NOC. GET `?after=<id>` -> `{messages, enabled}`; POST `{body}` (maks 4000). Aktif setelah tiket pernah dieskalasi (409 jika belum). Tidak pernah dikirim ke WhatsApp |
| POST | `/api/tickets/{id}/thread/read` | tandai chat privat dibaca; `unread` ada di daftar/detail tiket |
| POST | `/api/tickets/{id}/messages` | `{message_ids[]}` tautkan pesan tambahan (idempoten; harus satu chat) |
| GET | `/api/ws` | WebSocket: `{"type":"message","chat_id","message_id"}`, `{"type":"media",...}` (lampiran selesai diunduh), `{"type":"updated",...}` (satu pesan berubah, mis. lencana tiket), `{"type":"tickets","chat_id","ticket_id"}`, `{"type":"thread","ticket_id"}` atau `{"type":"chats"}` |

Webhook: lihat `docs/webhook-evolution.md`.

## Perintah CLI
```
server agent-add <username> <cs|noc|admin> <nama...>   # password acak dicetak sekali
server agent-passwd <username>                          # reset + keluarkan semua sesi
```

## Sinkron pesan, grup & kontak
Otomatis 5 detik setelah app start, lalu tiap 6 jam, dan saat webhook `GROUPS_UPSERT`,
`GROUP_UPDATE`, `GROUP_PARTICIPANTS_UPDATE`, `CONTACTS_UPSERT`, `CONTACTS_UPDATE` masuk.
Memakai Evolution: `POST /chat/findMessages/{instance}` (catch-up pesan terbaru hingga 72 jam ke belakang / maks 20 halaman, idempoten lewat `wa_message_id`), `GET /group/fetchAllGroups/{instance}?getParticipants=true`, dan `POST /chat/findContacts/{instance}`. Setiap langkah berjalan terpisah: satu gagal tidak membatalkan yang lain.
Daftar anggota hanya diganti jika Evolution mengirim anggota.
Anggota berformat `@lid` dipetakan ke nomor telepon bila Evolution menyertakannya.

## Lampiran dan foto profil
- **Metadata di DB, berkas di disk.** Tabel `media` (status `pending|ok|failed`, mime, nama, ukuran, sha256, `storage_path`)
  dan `pictures` (foto profil, BYTEA kecil, maks 2 MB). Berkas disimpan content-addressed
  `MEDIA_DIR/ab/cd/<sha256>` (berkas identik hanya sekali). **Masukkan `MEDIA_DIR` ke backup.**
- **Pesan masuk bermedia**: baris `media` berstatus `pending` dibuat saat pesan disimpan; worker latar belakang
  memanggil Evolution `POST /chat/getBase64FromMediaMessage/{instance}`, menyimpan berkas, langsung membuat thumbnail gambar (`MEDIA_DIR/thumb/...`) bila ukurannya besar, lalu mengirim event WebSocket `media` (gambar lama tetap didukung lewat pembuatan thumbnail lazy saat `?thumb=1`).
  Gagal: diulang dengan jeda bertahap (30 dtk x percobaan^2), maks 4 kali, lalu `failed`.
  Syarat: Evolution harus menyimpan pesan (default). Migrasi 5 mengantrekan pesan bermedia yang sudah ada.
- **Foto profil**: diunduh saat sinkron dari `picture_url` kontak/grup (https saja, alamat internal diblokir, maks 2 MB,
  harus benar-benar gambar). Foto diperbarui jika URL berubah. Evolution sering tidak memberi URL untuk banyak kontak;
  yang kosong tampil sebagai inisial.

## Tiket (Fase 3)
- Satu pesan boleh menjadi dasar banyak tiket; satu tiket boleh menautkan banyak pesan (`ticket_messages`,
  menyimpan `wa_message_id` asli). Tiket tidak pernah dihapus; pesan yang dihapus dari DB melepas tautannya (CASCADE).
- Status: `open`, `in_progress`, `resolved`, `closed`. Prioritas: `low|normal|high|urgent`.
- `Message.tickets` ([{id,number,status}]) ikut di setiap respons pesan sehingga UI menampilkan lencana nomor tiket.

## Alur, peran, eskalasi (Fase 4)
```
open -> in_progress -> escalated -> in_progress | resolved
          \-> resolved -> closed ; resolved/closed -> in_progress (buka ulang) ; open|in_progress -> closed
```
- **Peran**: `cs` (helpdesk) dan `admin` penuh. `noc` = **observer**: hanya melihat tiket yang pernah dieskalasi
  (`escalated_at` terisi, tetap terlihat walau tiket dibuka ulang), membaca detail/riwayat/pesan tertaut/lampiran
  tiket itu, memantau live chat pelanggan yang berada dalam jendela tiket (`[start_message_id .. end_message_id]`,
  mulai pesan pertama yang ditautkan ke tiket hingga pesan penutup yang ditandai CS; bila belum ada `end_message_id`
  maka terus mendapat update live via `/api/tickets/{id}/chat` dan WS), dan ikut chat privat. NOC tidak bisa membaca
  inbox, chat di luar jendela tiket, mengirim pesan WhatsApp, mengubah status/field/`end_message_id`, assign, atau melihat
  daftar agen (403). Foto profil tetap bisa dibaca semua peran.
- Penanggung jawab utama (`assignee_id`) + **kolaborator** (banyak). Chat privat milik tiket (bukan thread terpisah).
- **Riwayat** (`ticket_events`) hanya bertambah; eskalasi berulang setelah buka ulang tercatat berurutan.
- Event WebSocket baru: `{"type":"thread","ticket_id"}`; `tickets` kini membawa `ticket_id`. Role `noc` hanya menerima event tiket/thread yang relevan (pernah dieskalasi) serta event `message`/`media`/`updated` yang berada dalam jendela chat tiket eskalasi.
- Belum ada: SLA/penanda telat, notifikasi di luar app, layar admin agen/kategori.

## Layanan pelanggan (Fase 5)
Tabel: `customers` (nama unik tanpa beda huruf), `services` (`code` unik tanpa beda huruf; tidak dihapus, hanya
`active=false`), `chat_services` (banyak-ke-banyak), `ticket_services`. Semua endpoint di bawah hanya untuk `cs`/`admin`;
NOC melihat layanan hanya lewat detail tiket yang dieskalasi (`services` di respons tiket) dan tidak bisa memanggilnya (403).

| Metode | Path | Keterangan |
|---|---|---|
| GET | `/api/customers?q=` | autocomplete nama pelanggan |
| GET | `/api/services?q=&customer_id=&inactive=1&limit=` | cari di kode, pelanggan, lokasi, IP |
| POST / PUT | `/api/services`, `/api/services/{id}` | JSON `{customer, code, kind, bandwidth, location, ip_address, device, pic_name, pic_phone, notes, active}`; pelanggan dibuat otomatis dari nama; kode ganda -> 409 |
| POST | `/api/services/import?dry_run=1` | multipart field `file` (CSV, maks 2 MB / 5000 baris), header `X-Requested-With: fetch`. Respons `{dry_run, created, updated, errors:[{line,msg}]}`; baris salah dilewati |
| GET / POST | `/api/chats/{id}/services` | daftar / tautkan `{service_id}` (hanya layanan aktif) |
| DELETE | `/api/chats/{id}/services/{service}` | lepas tautan |
| POST / DELETE | `/api/tickets/{id}/services`, `/api/tickets/{id}/services/{service}` | tambah/lepas layanan pada tiket (tercatat di riwayat: `service_added`, `service_removed`) |

- `POST /api/tickets` menerima `service_ids`; bila kosong dan chat punya tepat satu layanan aktif, layanan itu dipakai.
- `GET /api/chats` membawa `services` per chat; `q` kini juga mencocokkan nama pelanggan dan ID layanan (juga di `GET /api/tickets?q=`, plus `service_id=`).
- CSV: header `customer|pelanggan`, `code|id_layanan|service_id` wajib; opsional `kind|jenis`, `bandwidth`, `location|lokasi`,
  `ip`, `device|perangkat`, `notes|catatan`, `pic_name`, `pic_phone`, `aktif`. Pemisah koma/titik koma/tab, UTF-8 (BOM boleh).
  Kode yang sudah ada diperbarui; kode ganda di berkas yang sama ditolak (baris kedua dst.).

## Laporan (Fase 6)
Hanya `cs`/`admin` (NOC 403). `from`/`to` = YYYY-MM-DD inklusif, zona waktu aplikasi; kosong = 30 hari terakhir; maks 366 hari.
Semua angka untuk tiket yang **dibuat** dalam periode.

| Metode | Path | Keterangan |
|---|---|---|
| GET | `/api/reports/summary` | `{created, still_active, escalated, by_status, by_priority, by_category, by_customer, by_service, per_day, first_response, resolution, agents}`; durasi `{n, avg_sec, p50_sec, p90_sec}` |
| GET | `/api/reports/tickets.csv` | satu baris per tiket (maks 20.000), UTF-8 BOM; sel berawalan `= + - @` diberi `'` agar tidak jadi rumus |

- Respons pertama = kejadian status->in_progress atau eskalasi pertama dikurangi waktu dibuat. Waktu selesai = perubahan status pertama ke resolved/closed dikurangi waktu dibuat. Tiket tanpa kejadian itu tidak dihitung (lihat `n`).
- `by_customer` memuat "(tanpa layanan)"; tiket dengan beberapa layanan dihitung sekali per pelanggan, tetapi sekali per layanan di `by_service`.

## Analisa AI (Fase 7)
| Metode | Path | Keterangan |
|---|---|---|
| GET | `/api/features` | `{ai: bool, send: bool, mode: "business"\|"personal", tickets: bool}` (`ai` aktif bila konfigurasi AI terisi; `send` aktif bila `SEND_ENABLED=true`; `mode` dari `APP_MODE`; `tickets=false` di mode personal, rute `/api/tickets*`, `/api/services*`, `/api/reports*`, `/api/customers`, `/api/ticket-categories`, dan `/api/chats/{id}/services*` tidak terdaftar sehingga `404`) |
| POST | `/api/chats/{id}/analyze?from=&to=` | JSON `{focus?}` (maks 500 karakter). Hanya `cs`/`admin`. Mengirim transkrip (sama dengan ekspor, maks 5000 pesan / 120.000 karakter) ke gateway AI. Respons `{analysis, messages, truncated}`. 503 bila AI belum dikonfigurasi, 429 bila < 5 detik sejak analisa sebelumnya oleh agen yang sama, 502 bila gateway gagal |

Transkrip diperlakukan sebagai data (prompt melarang mengikuti perintah di dalamnya). Isi percakapan keluar ke layanan AI eksternal.
