# Croc-Adapt v2 — Nén Thích ứng Theo Chunk cho `croc`

> **Đồ án Cuối kì — Môn Lập trình Mạng**  
> Nền tảng: fork từ [`schollz/croc v11.5.4`](https://github.com/schollz/croc/tree/v11.5.4) · Go thuần (không `cgo`, không thêm phụ thuộc mới ngoài `github.com/klauspost/compress`).

---

## 1. Giới thiệu & Các cải tiến chính

`croc` gốc chỉ sử dụng một thuật toán nén (`Huffman`) và lấy mẫu quyết định nén/không nén một lần ở đầu file. **`Croc-Adapt v2`** nâng cấp thành bộ điều khiển nén thích ứng theo từng chunk 32 KiB với 4 thành phần chính:

1. **Thang codec 6 mức (`src/adapt/codec.go`):** `raw`, `s2`, `zstd-fast`, `zstd-default`, `zstd-better`, và `zstd-best` (chỉ bật ở mạng chậm < 10 Mbps), tái sử dụng bộ nhớ qua `sync.Pool` (**`0 allocs/op`** trên hot path).
2. **Cost Model nút cổ chai đa luồng (`src/adapt/costmodel.go`):** Lấy cảm hứng từ *CompressStreamDB* (IEEE TKDE 2024), tối đa hóa tốc độ đầu-cuối `min(rate_send, rate_wire, rate_recv)` có tính cả chi phí mã hóa **AES-256-GCM** và số luồng của bên nhận, kèm tie-break 3% và hysteresis 5%.
3. **Bộ ước lượng băng thông chống nhiễu TCP buffer (`src/adapt/netest.go`):** Tổng hợp theo cửa sổ đa kết nối, đo `write_block_ratio` + cờ `link_limited` chống vòng lặp phản hồi sai, prior bảo thủ cho file nhỏ và EWMA bất đối xứng thích ứng nhanh khi mạng biến động (`50 → 1 Mbps`).
4. **Bộ lọc nhanh `ChunkGate` (`src/adapt/probe.go`) & Tiền xử lý có cấu trúc `②-lite` (`src/adapt/fileprobe.go`, `src/adapt/xform.go`):**
   - `ChunkGate`: quét 2 KiB trên stack (~2–4 µs/chunk, `0 allocs/op`), bypass ngay `raw` cho chunk khó nén và phân nhóm thống kê theo bucket 2D `(H × L)` để xử lý dứt điểm **file hỗn hợp**.
   - `②-lite` (lấy cảm hứng từ GPX `arXiv:2610.02236v2`, bật qua `CROC_ADAPT_XFORM=on`): phát hiện cấu trúc định kỳ theo vùng 4 MiB + biến đổi khả nghịch `stride2`, `columnar(p)`, `bf16_ortho` (890–1.600 MB/s) kèm cổng kiểm chứng MDL (`K=4`).

**Đảm bảo an toàn:** Tương thích ngược **100% cả 2 chiều** với `croc` gốc, giữ nguyên chức năng **Resume**, và đạt **840/840 lượt đo khớp SHA-256**.

---

## 2. Tóm tắt Kết quả Benchmark (so với `croc v11.5.4` gốc)

| Kịch bản | Mạng | `croc-v1` | **`v2-core-ChunkGate`** | Ghi chú |
|---|---|---:|---:|---|
| Văn bản (`text`) | 1 / 10 / 50 / 500 Mbps | 1,75 / 1,45 / 1,69 / 1,10× | **2,15 / 1,74 / 1,77 / 1,13×** | Byte trên dây giảm còn 42% |
| Log JSON (`log`) | 1 / 10 / 50 / 500 Mbps | 2,43 / 1,98 / 2,57 / 1,39× | **2,72 / 2,73 / 2,87 / 1,40×** | Byte trên dây giảm còn 26–28% |
| Không nén được (`random`, `zip`) | 1–500 Mbps | 0,99–1,00× | **0,99–1,01×** | Không làm chậm |
| Hỗn hợp 5 đoạn (`mixed`) | 1 / 10 / 50 / 500 Mbps | 1,20 / 1,05 / 0,93 / 0,98× | **1,41 / 1,35 / 1,32 / 1,10×** | Sửa triệt để lỗi `0,93×` của v1 |
| Dữ liệu có cấu trúc (`②-lite`) | 10 / 50 Mbps | — | **+1,42× – 1,91×** *(so với v2-core)* | Giảm thêm 31%–53% byte trên `wav16`, `table28` |

Xem đầy đủ số liệu, 95% Bootstrap CI, Oracle Regret và biểu đồ tại:
- [`docs/results.md`](docs/results.md) và [`docs/BaoCao_KetQua_Croc_Adapt_v2.docx`](docs/BaoCao_KetQua_Croc_Adapt_v2.docx)
- [`docs/decisions.md`](docs/decisions.md) · [`docs/dataflow.md`](docs/dataflow.md) · [`docs/agent.md`](docs/agent.md)

### Biểu đồ kết quả chính

![Ablation Speedup vs croc-orig](bench/results/charts/fig_ablation_speedup.png)

![Wire Bytes Ratio @ 50 Mbps](bench/results/charts/fig_ablation_wire_ratio.png)

![Phase 4 Go/No-Go II-lite](bench/results/charts/fig_phase4_gonogo.png)

---

## 3. Cài đặt, Biên dịch & Chạy nhanh

### 3.1. Biên dịch & kiểm thử (yêu cầu Go 1.27+)
```powershell
go build -o croc-adapt.exe .
go vet ./src/adapt ./src/croc
go test -race ./src/adapt
```

### 3.2. Truyền file thực tế (Cả cùng LAN lẫn khác mạng Hà Nội ↔ TP.HCM)
Bật chế độ `Croc-Adapt v2` bằng biến môi trường ở cả 2 máy:
```powershell
$env:CROC_ADAPT = "v2"
$env:CROC_ADAPT_T1 = "on"
$env:CROC_ADAPT_T2 = "on"
$env:CROC_ADAPT_T3 = "on"
```
- **Máy gửi (Hà Nội):** `.\croc-adapt.exe send <duong_dan_file>`
- **Máy nhận (TP.HCM):** `.\croc-adapt.exe <code_phrase>`

*(Mặc định khi `CROC_ADAPT` không đặt hoặc đặt `off`, chương trình hoạt động y hệt `croc v11.5.4` gốc.)*

### 3.3. Chạy lại Benchmark & Đo 2 máy thật
- Sinh dữ liệu mẫu (không commit lên Git do dung lượng ~110 MB):
  ```powershell
  go run ./bench/gen
  ```
- Hướng dẫn chi tiết đo thực tế 2 máy (Wi-Fi/LAN, Hà Nội ↔ TP.HCM qua relay công cộng, và PC ↔ Android Termux): xem [`docs/HuongDan_Do_ThucTe_2_May.md`](docs/HuongDan_Do_ThucTe_2_May.md) cùng bộ script tự động [`bench/realnet_recv.ps1`](bench/realnet_recv.ps1) và [`bench/realnet_send.ps1`](bench/realnet_send.ps1).

---

## 4. Cờ cấu hình Ablation (`CROC_ADAPT*`)

| Biến môi trường | Giá trị | Ý nghĩa |
|---|---|---|
| `CROC_ADAPT` | `off` \| `v1` \| `v2` | Tắt (gốc, mặc định) / bản v1 / bản v2 |
| `CROC_ADAPT_T1` | `on` \| `off` | `ChunkGate` (bypass entropy + bucket 2D) |
| `CROC_ADAPT_T2` | `on` \| `off` | `NetEstimator` (`off` dùng `CROC_ADAPT_BW`) |
| `CROC_ADAPT_BW` | `<Mbps>` | Băng thông cố định khi `T2=off` |
| `CROC_ADAPT_T3` | `on` \| `off` | Cost Model nút cổ chai |
| `CROC_ADAPT_XFORM` | `on` \| `off` | `②-lite`: `FileProbe` + biến đổi khả nghịch |
| `CROC_ADAPT_FORCE` | `<codec>` | Ép 1 codec cố định (`raw`, `s2`, `zstd-default`, `zstd-best`…) |
| `CROC_ADAPT_LOG` | `1` | Ghi log quyết định từng chunk ra CSV (`CROC_ADAPT_LOG_FILE`) |
