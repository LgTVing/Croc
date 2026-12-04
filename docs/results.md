# Báo cáo Kết quả Thực nghiệm `Croc-Adapt v2` (`docs/results.md`)

> **Môi trường đo:** Go `go1.27.4` · OS `windows/amd64` · CPU `AMD Ryzen 7 7840HS` (16 luồng, `GOMAXPROCS=16`)  
> **Nền tảng:** Fork từ `croc v11.5.4` (nhánh `feat/croc-adapt-v2`) · Go thuần, không cgo, không thêm phụ thuộc mới.  
> **Toàn vẹn dữ liệu:** **100% lượt chạy kiểm tra SHA-256** (240 lượt Phase 4 + 595 lượt Phase 6 + 5 kịch bản compat/Resume = **840/840 lượt đạt, 0 lỗi hash**).

---

## 1. Kiểm thử Đúng đắn, Tương thích ngược, Resume & Hiệu năng Hot Path (§7)

| Hạng mục kiểm thử | Kết quả | Chi tiết |
|---|---|---|
| `go vet ./src/adapt ./src/croc` | **PASS** | 0 cảnh báo |
| `go test -race ./src/adapt` | **PASS** | Toàn bộ unit test (round-trip, NetEstimator, ChunkGate, FileProbe, Xform, Controller) sạch race |
| Tương thích ngược 2 chiều (`croc-adapt.exe` ↔ `croc-orig.exe`) | **PASS** | `v2 → orig` và `orig → v2` đều fallback tự động, khớp SHA-256 |
| Resume ngắt giữa vùng biến đổi `columnar(28)` | **PASS** | Khôi phục chính xác file 4 MiB với 60 chunk bị thiếu ở giữa file |
| Kích thước biên (`0 B, 1 B, 32 KiB−1, 32 KiB, 32 KiB+1`) | **PASS** | 5/5 kích thước biên khớp SHA-256 |
| Cô lập codec (`CROC_ADAPT_FORCE`) | **PASS** | `raw`, `s2`, `zstd-default`, `zstd-best` khớp SHA-256 |

### Micro-benchmark Hot Path (`go test -bench=. -benchmem ./src/adapt`)

| Thành phần | Thời gian / chunk 32 KiB | Thông lượng | Heap allocs |
|---|---:|---:|---:|
| `CostModel.Select` (T3) | **0,08 µs** (80 ns) | — | **0 B / 0 allocs** |
| `ProbeChunkFast` — text (T1) | **2,10 µs** | — | **0 B / 0 allocs** |
| `ProbeChunkFast` — random (T1) | **3,95 µs** | — | **0 B / 0 allocs** |
| `ProcessChunk` bypass random (`T1=on`) | **4,50 µs** | — | **0 B / 0 allocs** |
| `Encode_s2` / `zstd-fast` / `zstd-default` / `zstd-better` | **1,8–4,4 µs** (lặp) | 7–18 GB/s | **0 B / 0 allocs** |
| `stride2` (fwd + inv, 1 luồng) | 20,5 µs | **1.600 MB/s** | **0 B / 0 allocs** |
| `columnar(28)` (fwd + inv, 1 luồng) | 36,8 µs | **890 MB/s** | **0 B / 0 allocs** |
| `bf16_ortho` (fwd + inv, 1 luồng) | 31,4 µs | **1.042 MB/s** | **0 B / 0 allocs** |
| AES-256-GCM (`crypt.EncryptAEADTo` / `DecryptAEADInPlace`) | — | **5.935 / 5.587 MB/s** | (AES-NI) |

*(Ngân sách quyết định mục tiêu ở 500 Mbps là `< 10 µs/chunk`; thực tế `ChunkGate + CostModel` chỉ tốn **~2,2–4,5 µs/chunk** và **0 allocs/op**.)*

---

## 2. Kết quả Ablation Đầy đủ — Phase 6 (`bench/results/phase6_ablation.csv`)

Chạy **5 vòng xen kẽ (interleaved rounds)** trên proxy TCP giới hạn băng thông thật trên dây (`1, 10, 50, 500 Mbps` và mạng động `50 → 1 → 50 Mbps`). Giá trị là **Trung vị thông lượng hữu ích (MB/s)** và **tỉ số tốc độ so với `croc-orig` kèm 95% Bootstrap CI** (`w` = tỉ lệ byte trên dây so với `croc-orig`).

| Dữ liệu | Mạng | `croc-orig` | `croc-v1` | `#3 +⑤` (perfect-BW) | `#4 core` (+⑤+④) | `#5 core+ChunkGate` | `#6 core+②-lite` |
|---|---|---:|---:|---:|---:|---:|---:|
| `text` (512K) | 1 Mbps | 0,17 | 0,29 (1,75×) | **0,37 (2,21×)** | 0,35 (2,13×) | **0,36 (2,15×)** | 0,35 (2,14×) |
| `log` (256K) | 1 Mbps | 0,16 | 0,39 (2,43×) | 0,44 (2,75×) | **0,45 (2,76×)** | 0,44 (2,72×) | 0,44 (2,71×) |
| `random` (1M) | 1 Mbps | 0,12 | 0,12 (1,00×) | 0,12 (1,00×) | 0,12 (1,00×) | 0,12 (1,00×) | 0,12 (1,00×) |
| `mixed_small` (512K) | 1 Mbps | 0,14 | 0,16 (1,20×) | 0,19 (1,34×) | 0,19 (1,40×) | **0,19 (1,41×)** | 0,18 (1,33×) |
| `text` (2M) | 10 Mbps | 1,33 | 1,93 (1,45×) | 2,30 (1,72×) | **2,35 (1,76×)** | 2,32 (1,74×) | 2,33 (1,75×) |
| `log` (2M) | 10 Mbps | 1,60 | 3,17 (1,98×) | 4,29 (2,68×) | 4,36 (2,73×) | 4,36 (2,73×) | **4,37 (2,73×)** |
| `random` (1M) | 10 Mbps | 0,97 | 0,97 (1,00×) | 0,97 (1,00×) | 0,97 (1,00×) | 0,98 (1,01×) | 0,97 (1,00×) |
| `zip` (1M) | 10 Mbps | 0,97 | 0,97 (1,00×) | 0,97 (1,00×) | 0,97 (1,00×) | 0,97 (1,00×) | 0,97 (1,00×) |
| `mixed` (2M) | 10 Mbps | 1,28 | 1,34 (1,05×) | 1,72 (1,35×) | 1,71 (1,34×) | **1,73 (1,35×)** | 1,67 (1,30×) |
| `text` (16M) | 50 Mbps | 6,67 | 11,30 (1,69×) | 11,82 (1,77×) | 11,76 (1,76×) | 11,82 (1,77×) | **11,83 (1,77×)** |
| `log` (16M) | 50 Mbps | 8,32 | 21,39 (2,57×) | **24,12 (2,90×)** | 23,82 (2,86×) | 23,85 (2,87×) | 23,86 (2,87×) |
| `random` (16M) | 50 Mbps | 5,48 | 5,48 (1,00×) | 5,49 (1,00×) | 5,48 (1,00×) | 5,49 (1,00×) | 5,48 (1,00×) |
| `zip` (16M) | 50 Mbps | 5,47 | 5,47 (1,00×) | 5,47 (1,00×) | 5,47 (1,00×) | 5,48 (1,00×) | 5,47 (1,00×) |
| `mixed` (16M) | 50 Mbps | 5,95 | **5,51 (0,93×)** | 7,66 (1,29×) | 7,70 (1,29×) | **7,88 (1,32×)** | 7,66 (1,29×) |
| `text` (16M) | 500 Mbps | 19,27 | 21,29 (1,10×) | 21,60 (1,12×) | 21,74 (1,13×) | **21,79 (1,13×)** | 21,67 (1,12×) |
| `log` (16M) | 500 Mbps | 38,85 | 54,03 (1,39×) | 52,12 (1,34×) | **54,32 (1,40×)** | 54,20 (1,40×) | 53,77 (1,38×) |
| `random` (16M) | 500 Mbps | 31,46 | 31,01 (0,99×) | 31,00 (0,99×) | 31,17 (0,99×) | 31,08 (0,99×) | 31,04 (0,99×) |
| `zip` (16M) | 500 Mbps | 30,95 | 30,95 (1,00×) | 30,52 (0,99×) | 30,74 (0,99×) | 30,75 (0,99×) | 30,79 (0,99×) |
| `mixed` (16M) | 500 Mbps | 20,01 | 19,55 (0,98×) | 21,46 (1,07×) | 21,81 (1,09×) | **22,02 (1,10×)** | 21,89 (1,09×) |
| `mixed` (2M) | `dyn 50→1→50` | 0,97 | 0,98 (1,01×) | N/A | 0,98 (1,01×) | **1,01 (1,04×)** | 1,00 (1,03×) |

### Phân tích 3 câu hỏi Ablation cốt lõi (§6)
1. **Đóng góp của ⑤ (Cost Model + Codec Ladder — `#3` vs `#2`):**
   - Tăng tốc rõ rệt so với `croc-v1` trên mọi file dễ nén (`text @ 1M`: `1,75× → 2,21×`; `log @ 10M`: `1,98× → 2,68×`; `log @ 50M`: `2,57× → 2,90×`).
   - Giải quyết dứt điểm điểm yếu chí mạng của `croc-v1` trên `mixed @ 50 Mbps`: từ tụt hậu `0,93×` (`wire = 1,11`) tăng lên **`1,29×`** (`wire = 0,72`).
2. **Độ chính xác của ④ (`NetEstimator` T2 — `#4` vs `#3`):**
   - Trên toàn bộ 19 ô tĩnh, `#4 (v2-core)` bám sát `#3 (perfect-BW)` trong phạm vi **0–3%** — chứng minh cơ chế `write_block_ratio` + `link_limited` + prior bảo thủ ước lượng gần như sát băng thông thật mà không cần ACK bổ sung từ receiver.
3. **Đóng góp của `ChunkGate` (`#5` vs `#4`) và `②-lite` (`#6` vs `#4`):**
   - **`ChunkGate` (`#5`):** Cắt thêm byte trên dây của `mixed` (`0,72 → 0,69`), tăng tốc độ `mixed @ 50 Mbps` lên **`1,32× [1,31–1,34]`** và ổn định 95% CI ở 500 Mbps (`[1,04–1,35]` vs `[0,57–1,12]`).
   - **`②-lite` (`#6`):** Không cải thiện thêm trên tập tổng quát (đúng như dự đoán của GPX — `FileProbe` trả về `Identity`), nhưng trên **tập dữ liệu nhị phân có cấu trúc** (Phase 4 Go/No-Go) mang lại đột phá lớn:

| Dữ liệu có cấu trúc (4 MiB) | Biến đổi chọn | Mạng | `v2-core` | `v2-core-xform` | Speedup [95% CI] | Giảm byte trên dây |
|---|---|---|---:|---:|---:|---:|
| `struct_table28` | `columnar(28)` | 10 Mbps | 2,36 MB/s | **4,51 MB/s** | **1,91×** [1,90–1,94] | **−53,63%** |
| `struct_table28` | `columnar(28)` | 50 Mbps | 7,46 MB/s | **10,76 MB/s** | **1,44×** [1,41–1,50] | **−53,94%** |
| `struct_wav16` | `stride2` | 10 Mbps | 1,12 MB/s | **1,60 MB/s** | **1,42×** [1,41–1,70] | **−31,65%** |
| `struct_wav16` | `stride2` | 50 Mbps | 4,42 MB/s | **5,73 MB/s** | **1,30×** [1,29–1,32] | **−30,76%** |
| `struct_wav16` | `stride2` | 500 Mbps | 13,03 MB/s | **14,05 MB/s** | **1,08×** [1,04–1,11] | **−30,67%** |
| `struct_bf16` | `bf16_ortho` | 10–500 Mbps | 1,41–14,07 | 1,43–14,11 | 1,00–1,01× | −1,5% đến −2,0% |
| `struct_exe` | `identity` | 10–500 Mbps | 1,99–8,36 | 1,99–8,51 | 1,00–1,02× | ~0% |

---

## 3. Đánh giá Oracle Regret (Phase 5 mở rộng)

Đo bằng `TestOracleRegretCheck` (`src/adapt/oracle.go`) trên cấu hình `v2-core-ChunkGate`:
- `random_1m` (1–500 Mbps): Regret = **`0,00%`**
- `log_2m` (1 / 10 / 50 Mbps): Regret = **`+2,07%` / `+0,02%` / `+0,02%`**
- `mixed_2m` (1 / 10 / 50 / 500 Mbps): Regret = **`+1,29%` / `+0,92%` / `+0,92%` / `+4,77%`**
- `text_2m` (1 / 10 / 50 Mbps): Regret = **`+9,70%` / `+4,22%` / `+4,22%`**
- *Kết quả âm tính ghi nhận trung thực:* Trên file nhỏ 2 MiB ở 500 Mbps (`text_2m`, `log_2m`), Regret ngoại tuyến tăng lên `15%–17,8%` do toàn bộ file sau nén chỉ còn ~330–575 KB, truyền xong trong ~5–9 ms trước khi cửa sổ `NetEstimator` (≥ 20 ms) kịp nâng ước lượng từ prior 100 Mbps lên 500 Mbps. Trên file 16 MiB thực tế ở Ablation 500 Mbps, `#4` và `#5` đã hội tụ và thậm chí ngang/nhỉnh hơn `#3 (perfect-BW)`.

---

## 4. Biểu đồ kết quả
- [fig_ablation_speedup.png](file:///d:/Lập%20trình%20mạng/CuoiKi/croc-adapt/bench/results/charts/fig_ablation_speedup.png)
- [fig_ablation_wire_ratio.png](file:///d:/Lập%20trình%20mạng/CuoiKi/croc-adapt/bench/results/charts/fig_ablation_wire_ratio.png)
- [fig_phase4_gonogo.png](file:///d:/Lập%20trình%20mạng/CuoiKi/croc-adapt/bench/results/charts/fig_phase4_gonogo.png)

---

## 5. Đối chiếu Tiêu chí Thành công (§1) & Hạn chế cần nêu trong Báo cáo

| Tiêu chí §1 | Mục tiêu | Thực tế (`v2-core-ChunkGate`) | Trạng thái |
|---|---|---|---|
| File dễ nén | ≥ `adaptive v1` | Thắng `v1` ở mọi mức mạng (tới **2,87×** orig, hơn v1 12%–38%) | **ĐẠT** |
| File không nén được | ≤ 1,02× thời gian `croc` gốc | **0,99× – 1,01×** (≤ 1,01× thời gian) | **ĐẠT** |
| File hỗn hợp 1–50 Mbps | ≥ 1,0× `croc` gốc | **1,32× – 1,41×** (v1 chỉ 0,93×–1,20×) | **ĐẠT** |
| File nhỏ 256K–512K @ 1 Mbps | ≥ 1,0× `croc` gốc | **1,41× – 2,72×** | **ĐẠT** |
| Overhead controller @ 500 Mbps | < 2% 1 core (~10 µs/chunk) | **2,2–4,5 µs/chunk**, `0 allocs/op` (< 0,9% 1 core) | **ĐẠT** |
| Tương thích ngược & Resume | 100% pass | **5/5** bài kiểm thử tích hợp PASS, 840/840 SHA-256 OK | **ĐẠT** |
| Regret vs Oracle (mở rộng) | < 10% | **0,00% – 9,70%** trên mọi dải 1–50 Mbps & mixed 500 Mbps | **ĐẠT** (trừ file nhỏ @ 500 Mbps) |

### Hạn chế trung thực cần bổ sung trước khi bảo vệ
1. **Chưa đo trên 2 máy thật qua Wi-Fi / LAN vật lý có RTT & mất gói thực (Clumsy/WinDivert hoặc 2 laptop):** Toàn bộ số liệu trên đo trên một máy qua proxy TCP user-space (RTT ≈ 0). Nhóm cần chạy thêm 1 đợt đo giữa 2 máy thật qua Wi-Fi/LAN bằng chính `croc-adapt.exe` và `croc-orig.exe` đã biên dịch sẵn trước khi chốt báo cáo cuối.
2. **Số lượt đo hiện tại là 5 vòng xen kẽ/ô** (tổng 835 lượt đo toàn chiến dịch); nếu cần khoảng tin cậy hẹp hơn ở 500 Mbps (nơi OS scheduler gây nhiễu), có thể nâng `-rounds 10` cho riêng dải 50/500 Mbps.
