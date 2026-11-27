# Riset: sync history Evolution API

Status: **belum diverifikasi**. Pencarian hanya mengembalikan judul halaman, jadi isi dokumentasi belum terbaca. Semua poin di bawah adalah dugaan kerja yang harus diuji di instance Evolution yang sebenarnya.

## Pertanyaan yang harus dijawab
1. Apakah history lama dikirim saat pairing pertama (scan QR)? Seberapa jauh ke belakang?
2. Apakah ada pengaturan instance untuk sync full history, dan apakah harus diaktifkan sebelum scan QR?
3. Event webhook apa yang membawa history (batch) dibanding pesan baru?
4. Apakah WAG dan personal chat sama-sama ikut?
5. Apakah `wa_message_id` dan timestamp asli ikut terbawa (penting untuk `origin_message_id` dan filter tanggal)?
6. Bagaimana media pada pesan history (hanya metadata, atau ada URL/base64)?

## Dugaan awal (perlu diuji)
- Evolution berbasis Baileys; history biasanya dikirim sekali saat pairing, terbatas oleh apa yang diberikan server WhatsApp ke perangkat tertaut.
- Ada pengaturan instance bernama mirip `syncFullHistory` dan event sejenis `MESSAGES_SET` / `messaging-history.set`.
- Hasil kemungkinan tidak lengkap sampai awal tahun.

## Cara uji (sekitar 30 menit)
1. Buat instance uji baru dengan sync history aktif, scan QR dengan nomor uji.
2. Aktifkan webhook semua event ke endpoint penampung (misal webhook.site atau server lokal yang mencatat payload).
3. Catat: event apa saja yang muncul, jumlah pesan, rentang tanggal tertua, contoh payload WAG dan personal.
4. Simpan contoh payload ke `docs/samples/` (hapus data pribadi) untuk bahan parser Fase 1.
5. Isi bagian "Hasil" di bawah.

## Hasil
(diisi setelah uji)

## Petunjuk bacaan
- https://doc.evolution-api.com/v2/en/configuration/webhooks.md
- https://doc.evolution-api.com/v2/api-reference/settings/set
- https://www.mintlify.com/EvolutionAPI/evolution-api/concepts/webhooks
