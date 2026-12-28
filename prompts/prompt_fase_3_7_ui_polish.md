# Prompt Fase 3.7 — UI/UX Polish & Visual Consistency (LensaData)

## Konteks
Setelah Fase 3.6 (Dynamic Domains, Role Assignment, Inherited Owner/Steward, dan menu `/ingestion`), seluruh fitur inti catalog sudah berjalan. Namun berdasarkan evaluasi visual 7 halaman utama (`Dashboard`, `Discover`, `Glossary`, `Lineage`, `Quality`, `Approvals`, `Admin`), tampilan saat ini masih terasa seperti prototipe/MVP yang kaku karena *nested borders* gelap, *double search bar*, dua warna primer yang saling berebut, shadow berlebih, serta halaman `Admin` yang terlalu panjang.

Tujuan fase ini adalah melakukan **UI/UX polish** secara menyeluruh tanpa mengubah kontrak API atau arsitektur backend. Seluruh build/verifikasi tetap mengikuti pola Docker-first di repo ini.

## 1. Design System & Konsistensi Global
Periksa styling global (`frontend/src/index.css` dan komponen shared di `frontend/src/components/`):
- **Hapus nested border gelap ("kotak di dalam kotak"):**
  - Di dalam card utama, jangan bungkus setiap item baris dengan border hitam pekat. Gunakan garis pemisah horizontal tipis (`divide-y divide-slate-100 dark:divide-slate-800`) dan subtle hover (`hover:bg-slate-50 dark:hover:bg-slate-800/50`).
- **Ringankan elevation / shadow:**
  - Ganti drop shadow tebal pada card dan container tabel dengan gaya flat modern: `border border-slate-200 dark:border-slate-800 shadow-xs` (atau tanpa shadow untuk container dalam).
- **Satukan warna aksen primer:**
  - Saat ini tombol CTA utama dan menu aktif sidebar memakai hitam pekat, sementara tombol `Search` di Dashboard dan link memakai hijau emerald.
  - Standarisasi agar hanya ada **satu hierarki aksen yang konsisten**:
    - Gunakan **emerald** (`emerald-600` / hover `emerald-700`) untuk CTA utama (`+ New Assertion`, `+ Propose Term`, `Search`, dll.) dan link aktif.
    - Gunakan **slate lembut** (`bg-slate-100 text-slate-900` dengan indikator garis/aksen emerald di kiri, atau dark slate yang selaras) untuk active item sidebar sehingga tidak terasa berat seperti blok hitam pekat.
- **Standarisasi warna status badge:**
  - `pass` / `approved` / `success` / `completed`: emerald/green soft.
  - `fail` / `error` / `failed`: rose/red soft (pastikan badge `fail` tidak lagi abu-abu netral).
  - `warn` / `pending` / `running`: amber soft.
  - `cancelled` / `draft` / `queued`: slate soft.

## 2. Hilangkan Duplikasi Search Bar
- Pertahankan search bar di topbar (`⌘K`) sebagai pintu pencarian global utama.
- Di **Dashboard**: hapus search bar kedua yang besar dan hapus 4 tombol shortcut yang menduplikasi sidebar kiri. Buat header greeting ringkas saja.
- Di **Discover** dan **Glossary**: pastikan input pencarian terlihat jelas sebagai *filter lokal* yang kompak di dalam toolbar halaman (bukan tiruan search bar hero global).

## 3. Perbaikan Spesifik Per Halaman

### Dashboard
- Ringkas area hero `Welcome to LensaData` agar *Governance Scorecard*, *Needs your approval*, dan *Attention Needed* langsung naik ke *above the fold*.
- **Governance Scorecard:** samakan *visual baseline* antara 4 metrik persentase (yang memiliki progress bar) dan 3 metrik hitungan (`PII Assets`, `Approved Terms`, `Pending Approvals`) agar sejajar dan rapi.
- **Attention Needed:** hapus border hitam pada setiap baris item, gunakan `divide-y`, dan ubah badge `fail` menjadi warna **merah/rose** agar konsisten dengan `error`.
- **Chip aset di bagian bawah** (`model fct_orders`, `seed country_codes`, dll.): bungkus dalam card berlabel jelas (mis. `Recently Updated Assets`) dengan tombol `View all →` ke `/discover`, atau hilangkan jika redundan.

### Discover
- Tambahkan toggle **List / Grid** view (sediakan compact **List/Row view** yang nyaman untuk memindai puluhan/ratusan aset, serta pertahankan Grid 2 kolom sebagai opsi).
- Rapikan style dropdown filter (`Domain`, `Asset Type`, `Certification`, `Run Status`) agar tidak terasa seperti native `<select>` kaku; pertimbangkan tampilan *facet* dengan counter hasil bila data tersedia dari API.
- Kurangi *visual noise* dari teks `? Unassigned owner` yang berulang—tampilkan secara lebih halus (atau selaraskan dengan label *inherited owner* dari Fase 3.6).

### Lineage
- Pada empty state awal (saat belum ada aset dipilih):
  - Ganti ikon segitiga peringatan (`⚠️`) dengan ikon graf/cabang netral (`GitBranch` / `Network`).
  - Tambahkan daftar **quick-pick asset chips** (mis. hingga 6 aset terbaru atau yang memiliki relasi lineage) agar user bisa langsung membuka graf dengan satu klik tanpa harus membuka dropdown panjang.

### Approvals
- **Label kolom `REQUEST`:** buat pemetaan label yang ramah manusia dan konsisten untuk semua tipe request (jangan campur raw `snake_case` seperti `asset_metadata_edit` dengan Title Case `Glossary Create`). Contoh: `Metadata Edit`, `Glossary Create`, `Glossary Update`, `Glossary Archive`.
- Tambahkan **counter badge** pada tab `Needs My Action` (mis. `Needs My Action (2)`) bila jumlah > 0.
- Rapikan format waktu kolom `CREATED` agar lebih natural (mis. waktu relatif seperti `12 menit lalu` atau format singkat `28 Des 2026, 15:24` dengan timestamp lengkap pada `title`/tooltip).

### Quality
- Ringkas container filter (`All domains`, `Any status`) agar tidak memakan lebar penuh dengan ruang kosong besar di kanan—satukan dalam satu baris toolbar kompak bersama counter jumlah assertion atau search kecil.
- Jadikan KPI card (`Total`, `Pass`, `Fail`, `Warn / unknown`) **dapat diklik** untuk langsung memfilter status tabel di bawahnya (dengan highlight halus pada kartu yang sedang aktif).

### Glossary
- Sembunyikan teks sub-label abu-abu di bawah nama istilah apabila nilainya identik dengan `display_name` (menghindari tampilan duplikat seperti `jelek` / `jelek`).
- Atur proporsi lebar kolom tabel (`NAME`, `DEFINITION`, `DOMAIN`, `STATUS`, `VERSION`) agar tidak menyisakan jurang ruang kosong ekstrem di layar lebar.

### Admin
- **Pecah halaman yang terlalu panjang menjadi tab yang bersih:**
  1. `Overview` — KPI ringkas (`Users`, `Roles`, `Domains`, `Permissions`, `Environment`, `API health`, role/permission aktif user saat ini).
  2. `Domains` — CRUD Dynamic Domains & default owner/steward (dari Fase 3.6).
  3. `Users & Roles` — Tabel/list `Users & bindings`, matriks `Roles → permissions`, dan referensi `Permissions` (menggunakan `divide-y` tipis, **tanpa** kotak border per baris).
  4. `Audit Logs` — Log terbaru dengan badge kategori berwarna (`auth`, `ingestion`, `governance`, `admin`) dan spacing tabel yang mudah di-scan.
  5. `Diagnostics` — Pindahkan tombol dev **`River Ping Job`** ke tab ini agar tidak mendominasi bagian atas halaman Admin.

## 4. Guardrails & Verifikasi
- Jangan ubah skema database, endpoint API, atau logika RBAC yang sudah berjalan.
- Pastikan seluruh perubahan tampilan tetap nyaman di **Light Mode** maupun **Dark Mode**.
- Jalankan pengecekan frontend:
  ```bash
  cd frontend && npm run lint && npm run build
  ```
- Jika dijalankan via Docker Compose, pastikan container frontend berhasil rebuild tanpa error:
  ```bash
  docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build web nginx
  ```
- Periksa ulang tampilan utama (`Dashboard`, `Discover`, `Glossary`, `Lineage`, `Quality`, `Approvals`, `Admin`, dan `Ingestion`) serta pastikan responsif pada lebar layar desktop standar (1280px–1440px).
- Perbarui `MEMORY.md` dengan ringkasan perubahan UI/UX Fase 3.7.
