# Prompt Eksekusi — LensaData: Pindahkan dbt Artifact Uploader ke Drawer Service & Rapikan Badge Status

> **Konteks:** Pada halaman **Settings → Ingestion → Services** (`frontend/src/pages/ingestion.tsx`), kartu **`Upload dbt Artifacts`** masih tampil permanen di bawah tabel `Services` (sisa desain Fase 3.6 sebelum ada *Service Registry* di Fase 4A). Karena baris service dbt (mis. `dbt Amman Platform`) sudah punya tombol **`Upload Artifacts`** sendiri, keberadaan uploader permanen di luar membuat alurnya ganda dan membingungkan (masih menampilkan dropdown `No dbt service` dan FQN prefix hardcoded `amman_snowflake`).
> Selain itu, pill status `ok` (`LAST TEST`) dan `completed` (`LAST RUN`) di baris Snowflake tampak melebar penuh ke samping dibanding badge `enabled`.

> **Target (Frontend-only, tanpa migrasi DB / perubahan kontrak API):**
> 1. **Hapus kartu permanen `Upload dbt Artifacts`** dari bawah tabel `Services`.
> 2. **Buat Drawer/Modal kontekstual `DbtUploadDrawer`** yang terbuka saat klik tombol **`Upload Artifacts`** di baris service dbt (dan tambahkan shortcut tombol **`Upload Artifacts`** di footer/header drawer `Edit Service` khusus platform `dbt`).
> 3. **Rapikan lebar badge `LAST TEST` dan `LAST RUN`** agar `w-fit` / `inline-flex` (tidak melebar penuh).
> 4. **Perbarui `README.md` dan `MEMORY.md`** untuk mencatat perubahan alur upload dbt dan status terbaru.

---

## 1. Aturan Wajib & Larangan Eksekusi

- **DILARANG membuka IDE browser atau menjalankan Playwright** (tidak perlu screenshot/browser automation; validasi visual akan dilakukan langsung oleh pengguna).
- **Zero native `<select>`:** tetap gunakan komponen di `frontend/src/components/ui/pickers.tsx` jika ada pilihan.
- **Jangan ubah backend/DB/OpenAPI:** gunakan endpoint `POST /api/v1/ingestion/dbt/upload` dan tipe di `frontend/src/api/client.ts` yang sudah ada.
- **Light & Dark mode penuh** (`dark:` variants, Tailwind v4).
- **Single accent hierarchy:** `emerald-600` (`hover:bg-emerald-700`) untuk tombol aksi utama (`Start dbt Ingestion`).

---

## 2. Perubahan Frontend yang Harus Dikerjakan

### 2.1 Buat Komponen `frontend/src/components/ingestion/dbt-upload-drawer.tsx`
Buat drawer kanan lebar (`max-w-2xl`, konsisten dengan `ServiceEditorDrawer`):
- **Props:**
  ```ts
  interface DbtUploadDrawerProps {
    open: boolean;
    service: ServiceItem | null; // wajib service platform='dbt'
    onClose: () => void;
    onUploaded: () => void; // trigger refetch Runs + switch/info ke tab Runs
  }
  ```
- **Sticky Header:**
  - Judul: `Upload dbt Artifacts`
  - Sub-label kontekstual: `<display_name>` + badge `dbt` + panah target `→ <target_service_name>` (jika ada `target_service`).
  - Tombol tutup `×`.
- **Body (`overflow-y-auto px-6 py-5 space-y-5`):**
  1. **Target Context Strip (read-only card kecil):**
     - Menampilkan `dbt Service` (`service.name`), `Target Service` (`service.target_service_name || '—'`), dan `FQN prefix` yang otomatis mengikuti target service (fallback ke `service.name` jika tidak ada target).
     - **Hapus** dropdown `No dbt service (use platform / service name)` dan input manual `Service name (FQN prefix)` — semua sudah terikat otomatis ke `service.id`.
  2. **3 Drop Zone File (vertikal atau grid yang lega tanpa teks terpotong):**
     - `manifest.json` (`Required`, emerald badge)
     - `catalog.json` (`Optional`, slate badge)
     - `run_results.json` (`Optional`, slate badge)
     - Tetap dukung drag-and-drop & klik `Choose file`, tampilkan nama file + ukuran + tombol hapus (`×`) saat file sudah dipilih.
  3. **Hint ringan di bawah drop zones:**
     - Catatan singkat bahwa setelah upload, proses ingestion akan berjalan di background dan statusnya bisa dipantau di tab **Runs**.
- **Sticky Footer:**
  - Kiri: indikator error validasi jika `manifest.json` belum dipilih atau upload gagal.
  - Kanan: `Cancel` dan **`Start dbt Ingestion`** (`bg-emerald-600`, disabled jika `!manifestFile || uploading`, loading spinner saat proses upload).
- **Saat berhasil (`202`):**
  - Tampilkan toast sukses (mis. `dbt ingestion queued`), reset state file, tutup drawer, dan panggil `onUploaded()`.

### 2.2 Update `frontend/src/pages/ingestion.tsx`
1. **Hapus** kartu permanen `Upload dbt Artifacts` (dan state collapse-nya) dari bawah tabel `Services`.
2. **State `uploadTargetService`:**
   - Saat user mengklik tombol **`Upload Artifacts`** pada baris service `dbt`, buka `<DbtUploadDrawer service={svc} ... />`.
   - Pada `onUploaded`, invalidate query `services` dan `ingestionRuns`, lalu arahkan ke tab **Runs** agar user langsung melihat run baru yang berjalan.
3. **Shortcut dari `Edit Service` (khusus dbt):**
   - Pada `ServiceEditorDrawer` (saat mode Edit & `platform === 'dbt'`), tambahkan tombol sekunder `Upload Artifacts` di header/footer yang menutup editor dan membuka `DbtUploadDrawer` untuk service tersebut.
4. **Empty state khusus jika belum ada service dbt:**
   - Di bawah tabel `Services` (hanya tampil jika `services.every(s => s.platform !== 'dbt')`), tampilkan 1 baris teks tipis atau biarkan tombol `+ Add Service` yang utama—**jangan** tampilkan kartu uploader permanen.
5. **Perbaiki lebar badge `LAST TEST` dan `LAST RUN` di tabel `Services`:**
   - Pastikan badge/pill status (`ok`, `failed`, `completed`, `running`, dll.) di kolom `LAST TEST` dan `LAST RUN` memakai `inline-flex w-fit self-start` sehingga ukurannya pas mengikuti teks seperti pill `enabled` (tidak melebar penuh ke lebar kolom).

### 2.3 Bersihkan State/Kode Mati
- Hapus state, handler, dan import yang hanya dipakai oleh kartu uploader lama di `ingestion.tsx` (`uploadServiceId`, `uploadPlatform`, `uploadServiceName`, `showUploader`, dsb.).

---

## 3. Dokumentasi (WAJIB)

Perbarui kedua file berikut setelah perubahan selesai:
1. **`README.md`**:
   - Sesuaikan petunjuk singkat cara upload artefak dbt (lewat **Settings → Ingestion → Services → klik `Upload Artifacts` pada service dbt**, bukan lagi form permanen di bawah tabel).
2. **`MEMORY.md`**:
   - Tambahkan ringkasan singkat perubahan UI ini di bagian Ingestion/UI polish terbaru (nama file baru `dbt-upload-drawer.tsx`, penghapusan kartu uploader permanen di tab Services, dan perbaikan `w-fit` pada badge `LAST TEST`/`LAST RUN`).

---

## 4. Automated Checks (Tanpa Browser / Tanpa Playwright)

Jalankan build & static check frontend berikut (jangan membuka IDE browser atau Playwright):
```bash
docker build -f frontend/Dockerfile --target builder -t lensadata-frontend-test ./frontend
docker run --rm lensadata-frontend-test sh -c "npm run lint && npx tsc --noEmit && npm run build"
```
- Pastikan `eslint`: 0 errors.
- Pastikan `tsc --noEmit`: 0 errors.
- Pastikan `rg "<select" frontend/src`: 0 matches.
- Rebuild container frontend:
  ```bash
  docker compose -f deploy/docker-compose.yaml --env-file .env up -d --build frontend
  ```

Setelah selesai, **berikan ringkasan file yang diubah serta daftar checklist manual singkat** untuk saya cek sendiri di browser.
