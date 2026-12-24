# Kyra di Ubuntu

Gunakan Go 1.26 atau lebih baru, MySQL, dan Ollama dengan model sesuai `OLLAMA_MODEL`. Jalankan dari direktori proyek. Untuk instalasi baru buat database `kyra` dengan charset utf8mb4, lalu isi konfigurasi lokal.

```bash
cp -n .env.example .env
chmod 600 .env
go build -o kyra .
./kyra migrate
./kyra urls
./kyra serve
```

Periksa dengan `curl http://127.0.0.1:8080/healthz`. Setelah mengedit .env, mulai ulang server. Migrasi membuat tabel kosong. Impor data lama jika diperlukan.

## WhatsApp dan NICEPAY

Atur `PUBLIC_BASE_URL` ke origin HTTPS publik yang meneruskan ketiga path dari `./kyra urls` ke port Kyra. Jangan publikasikan /benchmark/. Localhost hanya untuk pengujian lokal.

1. Isi `WHATSAPP_API_KEY`. Jika ada beberapa nomor, isi `WHATSAPP_FROM` dengan nomor toko berawalan 62. Jika gateway memakai WEBHOOK_SECRET khusus, salin ke `WHATSAPP_WEBHOOK_SECRET`.
2. Di [dashboard gateway](https://whatsapp.alfapublisher.id), edit nomor toko dan simpan URL WhatsApp dari `./kyra urls` (path /webhook/whatsapp). Gateway harus meneruskan body asli dan X-Webhook-Signature. Pemindaian QR dilakukan di dashboard.
3. Isi `NICEPAY_IMID`, `NICEPAY_MERCHANT_KEY` dan email penagihan yang sesuai di `NICEPAY_BILLING_EMAIL`. Gunakan sandbox sampai Checkout Redirect V2 metode 00 dan data penagihan telah diuji. Untuk produksi sesuaikan NICEPAY_BASE_URL dan kredensial bersama-sama.
4. Saat registrasi Kyra mengirim /payment/nicepay/return untuk browser dan /payments/nicepay/notification untuk POST form NICEPAY. Override URL di .env hanya jika memakai pemetaan path berbeda. Callback tidak mengubah pesanan. Kyra memeriksa token dan Status Inquiry sebelum menandai lunas. Tenggat 24 jam diperiksa setiap menit saat server aktif dan saat perintah order dibaca. Pembayaran terlambat tetap dapat diverifikasi.

Jalankan `go test ./...`. Untuk tes integrasi set KYRA_TEST_DSN ke DSN MySQL dengan izin membuat dan menghapus database uji sementara.

## Manajemen produk via CLI

Gunakan SKU unik tanpa spasi. Nama/deskripsi yang mengandung spasi perlu diberi tanda kutip.

```bash
# Tambah produk: SKU, nama, harga rupiah, berat gram, deskripsi
./kyra product add KYRA-TSHIRT "Kaos Kyra" 125000 250 "Kaos katun premium"

# Daftar produk aktif
./kyra product list

# Ubah produk (seluruh detail diberikan kembali)
./kyra product edit KYRA-TSHIRT "Kaos Kyra Oversize" 135000 280 "Katun premium oversize"

# Hapus aman: produk dinonaktifkan, riwayat pesanan tidak hilang
./kyra product delete KYRA-TSHIRT
```

## Master kota pengiriman

Pelanggan cukup menyebutkan nama kota (dan provinsi bila perlu); Kyra tidak akan meminta maupun menyebut ID teknis. Sebelum menerima pesanan dari kota tersebut, masukkan mapping ID pengiriman sekali melalui CLI:

```bash
# ID pengiriman, nama kota, provinsi
./kyra city add 33 "Banjarbaru" "Kalimantan Selatan"

# Cari atau lihat semua kota yang sudah tersedia
./kyra city list Banjarbaru
./kyra city list

# Ubah atau hapus mapping kota
./kyra city edit 33 "Banjarbaru" "Kalimantan Selatan"
./kyra city delete 33
```

Data ini disimpan dalam tabel `shipping_cities`. Saat invoice dibuat, Kyra mencari ID pengiriman berdasarkan kota/provinsi pelanggan dan menyimpan ID tersebut pada pesanan.

## Perilaku agent dan pesanan

Setiap pesan masuk disimpan di `conversations`. Data form pelanggan (`nama`, `alamat`, `kota`, dan `provinsi`) juga disimpan langsung di tabel `customers`, bukan hanya di ringkasan model. Pelanggan dapat menyalin lalu mengisi form dari Kyra; nilai yang sudah terisi tidak akan ditanyakan ulang. Riwayat percakapan terbaru, ringkasan, dan katalog dikirim ke Ollama pada setiap balasan agar pilihan produk tetap terbawa.

Agent menggunakan gaya bahasa Indonesia yang santai dan semi formal. Setelah data produk/kuantitas, nama penerima, alamat, dan kota tujuan lengkap, Kyra terlebih dahulu mengirim ringkasan pesanan berisi produk, ongkir, total pembayaran, dan alamat pengiriman. Checkout NICEPAY baru dibuat setelah pelanggan membalas `konfirmasi pesanan`. Kyra tidak menanyakan ekspedisi kepada pelanggan; sistem mencocokkan kota dengan master kota, menghitung total berat, lalu memilih tarif pengiriman paling murah secara otomatis.

Kyra hanya melayani percakapan terkait produk toko, pesanan, pengiriman, dan pembayaran. Pertanyaan di luar ruang lingkup—misalnya pembuatan program, politik, atau pengetahuan umum—ditolak secara sopan oleh program sebelum diteruskan ke Ollama, sehingga tidak memakai kapasitas GPU.

## Antrean Ollama

Pesan WhatsApp diproses secara FIFO oleh satu worker. Artinya, Kyra menunggu respons Ollama dan pengiriman balasan untuk satu pesan selesai sebelum memproses pesan berikutnya. Ini mencegah beberapa request Ollama berjalan bersamaan pada GPU. Kapasitas antrean dapat diatur melalui `MESSAGE_QUEUE_SIZE` (bawaan `100`); ketika penuh, webhook mengembalikan HTTP `503` agar gateway dapat mencoba mengirim ulang pesan tersebut.

`STORE_ORIGIN_CITY_ID` adalah ID asal pengiriman internal.

## Uji daya Kyra dan Ollama

`power_benchmark.py` mengirim pesan `Halo` langsung ke endpoint lokal Kyra, kemudian Kyra memanggil Ollama. Jalur ini tidak melewati WhatsApp gateway, tidak mengirim pesan WhatsApp, dan tidak menulis riwayat/customer ke database. Skrip mengambil sensor dari LibreHardwareMonitor Web Server (`http://127.0.0.1:8085/data.json`) setiap 0,5 detik dan membuat `summary.json`, `telemetry.csv`, serta `failures.json`.

Build dan jalankan ulang server terlebih dahulu agar endpoint benchmark tersedia:

```bash
go build -o kyra .
./kyra serve
```

Di terminal lain jalankan (Python 3.9+; tidak perlu memasang package):

```bash
python3 ./power_benchmark.py --count 1000 --message Halo
```

Jumlah pesan, interval sampling, dan baseline dapat diatur, misalnya `--count 100 --interval 0.25 --baseline-seconds 15`. Hasil menampilkan daya rata-rata CPU/GPU ketika idle dan saat beban, selisih dari baseline, daya puncak, energi total (Wh), energi per pesan sukses (Wh), suhu rata-rata/puncak, utilisasi, clock, putaran kipas GPU, throughput, dan latensi. Secara fisik energi per pesan adalah metrik yang tepat; watt adalah laju konsumsi daya sehingga dilaporkan sebagai rata-rata selama beban dan kenaikannya dari baseline.

Untuk benchmark remembering, gunakan skrip berikut. Request pemanasan membuat customer dan pesanan sintetis khusus benchmark di MySQL dengan status `paid`. Setiap request beban kemudian membaca remembering, riwayat, serta status pesanan tersebut dari MySQL dan mengirim konteksnya ke Ollama, tetap tanpa mengirim WhatsApp atau menulis percakapan.

```bash
python3 ./power_benchmark_remembering.py --message "Bagaimana status pesanan saya?" --count 100
```

Hasilnya disimpan terpisah di `benchmark_results_remembering`. Rebuild dan restart server Kyra setelah memperbarui kode agar endpoint `/benchmark/remembering` tersedia.
