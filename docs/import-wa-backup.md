# Impor history dari backup WhatsApp (crypt15)

Sumber: `msgstore.db.crypt15` (backup lokal/Google Drive yang dienkripsi end-to-end) + kunci 64 karakter hex.

```bash
set -a; source .env; set +a
# simpan kunci di berkas (chmod 600) agar tidak muncul di daftar proses/riwayat shell
echo "<64 hex>" > ~/wa.key; chmod 600 ~/wa.key

# 1. cek dulu, tanpa menulis ke database
CGO_ENABLED=0 go run ./cmd/server import-wa --file msgstore.db.crypt15 --key-file ~/wa.key --dry-run

# 2. impor (boleh dibatasi tanggal/chat; tambahkan --media-dir bila membawa folder Media)
CGO_ENABLED=0 go run ./cmd/server import-wa --file msgstore.db.crypt15 --key-file ~/wa.key \
    --media-dir ~/Downloads/com.whatsapp.w4b/"WhatsApp Business" \
    --since 2026-01-01 --chat 120363xxxx@g.us
```
Alternatif kunci: variabel `WA_BACKUP_KEY` atau `--key` (kurang aman).

Perilaku
- Dekripsi di memori (butuh RAM sekitar 2-3x ukuran berkas), hasil SQLite ditulis ke berkas sementara 0600 yang dihapus setelah selesai.
- `key_id` WhatsApp dipakai sebagai `wa_message_id`, sama dengan id dari Evolution: pesan yang sudah masuk lewat webhook **tidak ditimpa** (hanya memperbarui `wa_status` centang 1/2/biru jika backup memiliki status lebih tinggi); menjalankan ulang aman (idempoten).
- Dilewati: status/broadcast, chat berbasis LID yang tidak punya pemetaan di `jid_map`, pesan sistem, pesan dihapus, tanpa id/waktu. Alasannya dicetak. Chat/pengirim `@lid` yang memiliki pemetaan di `jid_map` otomatis dipulihkan ke nomor `@s.whatsapp.net`.
- Tanpa `--media-dir`: hanya teks/caption (`text_data` dan `media_caption`) + tipe pesan yang diimpor. Dengan `--media-dir`: berkas lokal dari folder `Media/` dicocokkan dengan `message_media.file_path`, disalin ke `MEDIA_DIR` (content-addressed SHA-256), langsung dibuatkan thumbnail gambar bila besar, dan ditautkan ke tabel `media` berstatus `ok` (pesan yang sudah punya media `ok` tidak ditimpa).
- Nama grup diisi bila chat belum bernama; pengirim grup memakai JID (nama tampil mengikuti kontak yang tersinkron).
- Backup multi-file/format crypt12/14 belum didukung (pesan galat jelas).
- Perlu modul `modernc.org/sqlite`: `go get modernc.org/sqlite && go mod tidy`.
