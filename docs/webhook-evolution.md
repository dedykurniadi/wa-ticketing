# Memasang webhook Evolution ke app ini

Endpoint app: `POST /webhook/evolution`

## Keamanan
App menolak (401) request tanpa secret yang cocok dengan `WEBHOOK_SECRET`:
- Cara utama: header `X-Webhook-Secret: <secret>`
- Cadangan: query `?token=<secret>` (token bisa tercatat di access log proxy, pakai hanya jika header tidak bisa diatur)

## Mengatur webhook di instance Evolution (v2)
Gunakan instance UJI dulu, bukan instance yang dipakai Chatwoot.

```bash
curl -X POST "https://EVOLUTION_HOST/webhook/set/NAMA_INSTANCE" \
  -H "apikey: API_KEY_EVOLUTION" \
  -H "Content-Type: application/json" \
  -d '{
    "webhook": {
      "enabled": true,
      "url": "https://DOMAIN_APP/webhook/evolution",
      "headers": { "X-Webhook-Secret": "ISI_WEBHOOK_SECRET" },
      "byEvents": false,
      "base64": false,
      "events": ["MESSAGES_UPSERT", "MESSAGES_UPDATE", "MESSAGES_DELETE", "CHATS_UPDATE", "SEND_MESSAGE", "GROUPS_UPSERT", "GROUP_UPDATE", "GROUP_PARTICIPANTS_UPDATE", "CONTACTS_UPSERT", "CONTACTS_UPDATE"]
    }
  }'
```

Bentuk body di atas berdasarkan dokumentasi Evolution v2 yang diingat, belum diuji
terhadap instance sungguhan. Jika Evolution menolak, cocokkan dengan dokumentasi
versi yang terpasang (v2.3.7).

## Yang diproses
- `MESSAGES_UPSERT`: pesan masuk dan pesan yang dikirim dari HP
- `MESSAGES_UPDATE`: perubahan status kirim/terima/dibaca pesan (`SERVER_ACK`, `DELIVERY_ACK`, `READ`, `PLAYED`) untuk ikon centang 1/2/biru (sekaligus memajukan batas baca chat bila pesan masuk bertanda `READ`/`PLAYED`)
- `MESSAGES_DELETE`: menandai pesan yang dihapus (*Delete for Everyone*) di aplikasi tanpa menghapus isi aslinya
- `CHATS_UPDATE`: saat HP WA membuka/membaca chat (`unreadCount: 0`), batas baca chat di aplikasi ikut dimajukan otomatis
- `SEND_MESSAGE`: pesan yang dikirim lewat API Evolution
- `GROUPS_UPSERT`, `GROUP_UPDATE`, `GROUP_PARTICIPANTS_UPDATE`, `CONTACTS_UPSERT`, `CONTACTS_UPDATE`:
  memicu sinkron ulang grup/anggota/kontak (ditunda 8 detik dan digabung)
- Disimpan: teks, caption, jenis pesan (image/video/audio/document/dll), payload asli (`raw`)
- Dilewati: reaksi, edit, hapus, update polling, status/broadcast/newsletter
- Media belum diunduh; hanya jenis dan caption yang disimpan

## Perilaku
- Pengiriman ulang pesan yang sama tidak membuat duplikat (unique `chat_id + wa_message_id`).
- Event dari instance selain `EVOLUTION_INSTANCE` diabaikan (dan dicatat sebagai warning).
- Gagal menyimpan ke DB membalas 500 supaya Evolution bisa mencoba ulang.

## Verifikasi
```bash
# setelah pesan masuk
docker compose exec postgres psql -U wa -d wa_ticketing \
  -c "select c.jid, c.type, m.from_me, m.msg_type, left(m.body,40), m.sent_at from messages m join chats c on c.id=m.chat_id order by m.id desc limit 10;"
```
