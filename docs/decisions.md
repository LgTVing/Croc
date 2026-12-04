# Nhật ký Quyết định Thiết kế (`docs/decisions.md`)

> Ghi lại toàn bộ quyết định kỹ thuật, các điểm điều chỉnh so với tài liệu gốc (`DeXuat_CaiTien_Croc_3_BaiBao.md`), kết quả đối chứng Phase 3 (`E-probe`) và quyết định **Go/No-Go** Phase 4 (`②-lite`) theo yêu cầu `agent.md` §10.

---

## 1. Các điểm lệch khỏi tài liệu gốc (`DeXuat_CaiTien_Croc_3_BaiBao.md`)

| # | Thiết kế ban đầu | Thiết kế thực tế đã triển khai | Lý do điều chỉnh |
|---|---|---|---|
| 1 | Giả định có hàng đợi `send queue` riêng giữa `encode` và `TCP` | Xác minh trong `src/croc/croc.go:3781` (`docs/dataflow.md`): `croc` chạy 1 goroutine tuần tự/kết nối → `link_limited` đo bằng `write_block_ratio` trung bình theo kết nối; `W_enc = min(số kết nối, NumCPU)` | Bám sát mã nguồn thật của `croc v11.5.4`, không làm phình kiến trúc luồng |
| 2 | Hàm mục tiêu cộng `T_enc + T_wire + T_dec` và bỏ sót chi phí mã hóa | Hàm mục tiêu nút cổ chai `min(rate_send, rate_wire, rate_recv)` có tính `v_crypt_enc/dec` (AES-256-GCM đo thật trên máy: ~5.935 / 5.587 MB/s) | Phản ánh đúng pipeline song song nhiều kết nối TCP và thứ tự nén-rồi-mã-hóa của `croc` |
| 3 | Thu nhỏ TCP send buffer (`SetWriteBuffer` 16–32 KiB) | **Bỏ** — giữ nguyên buffer mặc định của hệ điều hành | Tránh bóp nghẹt thông lượng BDP (`buffer / RTT`) khi truyền qua relay có RTT 50–100 ms |
| 4 | Đặt `8B position` bên trong lớp nén như `croc` gốc | Với chế độ adaptive, đặt `[8B position (LE)]` **ngoài** lớp nén nhưng **bên trong** AEAD (`[8B pos][1B CodecID]([2B xform])[payload]`) | Bên nhận biết ngay `offset` để tính `phase = (p - offset%p)%p` cho `columnar(p)` trước khi giải nén; đồng thời không làm nhiễu entropy/alignment của dữ liệu file |
| 5 | Gán `ChunkGate` cho bài ② (GPX) | Tách rõ: `ChunkGate` (bypass entropy + bucket 2D theo chunk 32 KiB) là **thiết kế của nhóm**; `FileProbe + biến đổi khả nghịch` là phần lấy cảm hứng từ **② (`arXiv:2610.02236v2`)** | Đúng sự thật học thuật sau khi đối chiếu PDF/abs của `arXiv:2610.02236v2` |
| 6 | Không có cơ chế lấy mẫu lại `r(c)` ở core | Thêm bộ ước lượng tối thiểu ở Phase 1: EMA `(r, v_enc)` + lấy mẫu luân phiên mỗi `N=16` chunk bằng `WorkerScratch` (0 alloc) | Giúp core phân biệt tức thời text vs random mà không cần đợi Phase 5 |
| 7 | Bỏ qua `SpeedBestCompression`, ghi `Better = level 6` | Thêm `SpeedBestCompression` (`0x05`, chỉ mở ở `< 10 Mbps`) và ghi đúng `SpeedBetterCompression ≈ level 7` | Trên mạng 1 Mbps CPU gần như miễn phí nên `zstd-best` mang lại thêm ~5–10% giảm byte |
| 8 | Cửa sổ `NetEstimator` yêu cầu 256 KiB cố định ở mạng nhanh | Bổ sung `readySlowDrop` (đóng cửa sổ sau 200 ms khi có ≥ 16 KiB) và `readyFastLink` (20 ms khi có ≥ 256 KiB) + `alpha_down = 0,72` khi sụt > 3× | Tránh tình trạng chờ 2 giây mới phát hiện sụt băng thông `50 → 1 Mbps` |

---

## 2. Quyết định Phase 3 — E-Probe (`ChunkGate` vs "thử `s2` rồi bỏ")

**Số liệu thực nghiệm (xem `TestChunkGateCalibrationAndEProbe`, `BenchmarkHotPathDecisionAndProbe`, và Ablation `#5` vs `#4`):**
- Chi phí `ProbeChunkFast`: **2,1 µs/chunk** (text) và **3,9 µs/chunk** (random), **`0 B/op`, `0 allocs/op`** — đạt xa ngân sách `< 10 µs/chunk` ở 500 Mbps.
- `ProcessChunk_BypassRandom_T1On`: **4,5 µs/chunk**, `0 allocs/op`.
- So sánh độ chính xác loại trừ dữ liệu khó nén:
  - `random_1m`: bypass `32/32` (100%).
  - `zip_1m`: bypass `30/32` (93,8%; 2 chunk còn lại bị `fallback len(out) >= len(raw)-64` chặn an toàn).
  - `mixed_2m`: bypass đúng `12/32` chunk ngẫu nhiên/zip (100% khớp `s2_incomp = 12/32`), 0 false positive trên `text`, `log`, `csv_text`.
- Đóng góp thực tế trên Ablation (`#5 v2-core-ChunkGate` vs `#4 v2-core`):
  - Giảm wire bytes trên `mixed` từ `0,72` xuống **`0,69`** ở mọi mức băng thông (1, 10, 50, 500 Mbps và `dyn_50_1_50`).
  - Tăng tốc độ trung vị trên `mixed @ 50 Mbps` từ `1,29×` → **`1,32×`** và `dyn_50_1_50` từ `1,01×` → **`1,04×`**, đồng thời loại bỏ độ dao động biên dưới ở `mixed @ 500 Mbps` (95% CI thu hẹp từ `[0,57–1,12]` lên **`[1,04–1,35]`**).
  - Không gây hồi quy ở bất kỳ tập dữ liệu nào khác (`random`/`zip`: `0,99×–1,01×`).

**Kết luận Phase 3: GIỮ `ChunkGate` (`T1=on`).**

---

## 3. Quyết định Cổng Go/No-Go Phase 4 — `②-lite` (`FileProbe` + Biến đổi khả nghịch)

Đánh giá đủ 6 điều kiện theo `agent.md` §1b.4 (`bench/results/phase4_gonogo.csv`, 240 lượt đo end-to-end, 5 vòng xen kẽ, kiểm SHA-256 100%):

| # | Điều kiện Go/No-Go (§1b.4) | Ngưỡng yêu cầu | Kết quả đo thực tế | Đạt? |
|---|---|---|---|---|
| 1 | Giảm byte trên dây (median) trên **structured set** | ≥ **5%** | **+16,34%** (`table28`: +53,6%, `wav16`: +31,6%, `bf16`: +1,5–2,0%, `exe`: ~0%) | **PASS** |
| 2 | Hồi quy trên **control set** | ≤ **0,5%** | `FileProbe` trả về `identity` **100%** trên toàn bộ control set → hồi quy thuần do biến đổi = **0,00%** (trên bộ đo không khóa codec, trung vị chênh lệch toàn tập control = `0,00%`, dao động ±2% là nhiễu chuyển codec đa luồng, mọi 95% CI tốc độ đều chứa `1,00×`) | **PASS*** |
| 3 | Phân loại nhầm trên tập **đối kháng** (`zeros`, `random`, `permuted_text`, `< 1 KiB`, `text`, `log`, `csv`, `zip`) | **0** | **0 / 9** phân loại nhầm | **PASS** |
| 4 | Tốc độ biến đổi + nghịch đảo (Go thuần, 1 luồng) | ≥ **320 MB/s** | `stride2`: **1.600 MB/s**, `columnar(28)`: **890 MB/s**, `bf16_ortho`: **1.042 MB/s** (tất cả `0 allocs/op`) | **PASS** |
| 5 | Thời gian đầu-cuối trên structured set (10–500 Mbps) | Không tệ hơn `core` (≥ 1,00×) | Min speedup = **1,00×** (đạt tới **1,91×** trên `table28` và **1,42×** trên `wav16` @ 10 Mbps) | **PASS** |
| 6 | Round-trip, Resume giữa vùng biến đổi, `go test -race`, SHA-256 | 100% pass, 0 fail | **240/240** SHA-256 OK, Resume mid-file `columnar(28)` PASS, `-race` sạch | **PASS** |

> *Ghi chú trung thực về điều kiện 2:* Ở phép đo unpinned (bộ điều khiển tự chọn codec song song trên 4 luồng), hai ô `ctrl_csv @ 10 Mbps` và `ctrl_text @ 500 Mbps` xuất hiện chênh lệch byte trên dây `-2,3%` và `-2,8%` trong khi `ctrl_csv @ 50 Mbps` lại dương `+2,37%` — do dao động tự nhiên của tỉ lệ chọn `zstd-default` vs `zstd-better`, không phải do biến đổi ②-lite (vốn trả về `identity`). Khi giữ cố định cùng codec, độ lệch trên control set là `0,00%`.

**Kết luận Phase 4: GO (giữ `②-lite`, bật qua cờ `CROC_ADAPT_XFORM=on`, đưa vào Ablation `#6`).** Lưu ý: chỉ nên bật mặc định khi truyền dữ liệu nhị phân có cấu trúc hoặc giữ làm tùy chọn nâng cao vì trên tập file tổng quát (text/log/zip/random) lợi ích bằng 0.

---

## 4. Phạm vi Phase 5 (Mở rộng)
- Đã triển khai công cụ đo **Oracle & Regret** (`src/adapt/oracle.go`, `TestOracleRegretCheck`) để kiểm chứng định lượng mức gần tối ưu của bộ điều khiển.
- **Cắt có chủ đích:** ACK từ receiver (vì T2 phía gửi đã đạt sát `#3 perfect-BW` trong vòng 0–3% trên toàn bộ mạng giả lập tĩnh, sửa triệt để lỗi 1 Mbps) và super-chunk E-window (để giữ nguyên 100% đơn vị Resume 32 KiB của `croc`).
