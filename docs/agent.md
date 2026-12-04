# agent.md — Hướng dẫn triển khai `Croc-Adapt v2`

> Dành cho AI coding agent (Claude Code / Cursor / Copilot…) và các thành viên nhóm làm việc trên fork của `croc` (nền: v11.5.4).
> Tài liệu gốc: `DeXuat_CaiTien_Croc_3_BaiBao.md`. File này **chỉnh lại thiết kế gốc** sau khi rà soát tính hợp lý; khi hai tài liệu mâu thuẫn, **agent.md thắng**.

---

## 0. Quy tắc làm việc (đọc trước khi viết code)

1. **Đo trước, tối ưu sau.** Không thêm tầng nào nếu chưa có benchmark chứng minh tầng đó cần thiết. Mỗi PR phải kèm số liệu trước/sau.
2. **Mọi tính năng mới phải tắt/bật được bằng cờ** (xem §6) để chạy ablation. Mặc định phải tái tạo đúng hành vi `croc` gốc khi tắt hết.
3. **Không phá tương thích ngược**: sender `adaptive-v2` + receiver `croc` gốc phải truyền file đúng (tự fallback).
4. **Không phá Resume**: chỉ số chunk và offset gốc của `croc` giữ nguyên ý nghĩa.
5. **Dữ liệu phải khôi phục từng bit**: mọi benchmark kiểm SHA-256 100% lượt chạy; sai hash = lượt chạy bị loại và phải điều tra.
6. **Đừng tin tên hàm/cấu trúc trong tài liệu**: trước khi sửa, đọc mã thật trong `src/croc`, `src/compress`, `src/models`, `src/comm` và ghi lại đường đi của chunk (đọc file → nén → mã hóa → ghi socket → nhận → giải mã → giải nén → ghi file) vào `docs/dataflow.md`.
7. Go thuần, không cgo, không thêm phụ thuộc ngoài `github.com/klauspost/compress` (đã có `s2`, `zstd`).
8. Hot path (mỗi chunk) **không cấp phát heap, không khóa**. Dùng `sync.Pool`, `atomic`.

---

## 1. Mục tiêu và tiêu chí thành công

**Mục tiêu:** chọn codec cho **từng chunk** sao cho tổng thời gian truyền đầu-cuối nhỏ nhất, trên mọi dải mạng 1–500 Mbps và mọi loại dữ liệu.

| Chỉ số | Mục tiêu | Phạm vi |
|---|---|---|
| File dễ nén | ≥ `adaptive v1` (không tụt) | Bắt buộc (core) |
| File không nén được | ≤ 1,02× thời gian `croc` gốc | Bắt buộc (core) |
| File hỗn hợp, 1–50 Mbps | ≥ 1,0× so với `croc` gốc (kiểm chứng lại v1 ở Phase 0) | Bắt buộc (core) |
| File nhỏ 256 KiB–4 MiB @ 1 Mbps | ≥ 1,0× so với `croc` gốc | Bắt buộc (core) |
| Overhead controller @ 500 Mbps | < 2% CPU của một core cho riêng phần quyết định (≈ 2.000 chunk/s → ngân sách ≈ **10 µs/chunk** cho cost model + ChunkGate nếu bật) | Bắt buộc (core) |
| Tương thích ngược & Resume | 100% pass | Bắt buộc (core) |
| Regret so với Oracle | < 10% (stretch: < 5%) | Mở rộng (chỉ áp dụng nếu làm Phase 5) |

---

## 1b. Chiến lược kết hợp bài báo (QUYẾT ĐỊNH CHỐT)

### 1b.1 Kết luận

| Lớp | Bài | Vai trò | Trạng thái |
|---|---|---|---|
| **Lõi (bắt buộc)** | ⑤ CompressStreamDB (cost model) + ④ OTA (ước lượng mạng ngắn hạn) | chọn codec theo chi phí đầu-cuối, theo băng thông thực | **Luôn làm** |
| **Mở rộng có cổng** | ② GPX → chỉ bản rút gọn **②-lite** | phát hiện cấu trúc + biến đổi khả nghịch trước khi nén | **Chỉ giữ nếu qua cổng Go/No-Go (§1b.4)** |

Nếu ②-lite không qua cổng, dự án vẫn trọn vẹn với ④+⑤. Khi đó ghi ② vào báo cáo như **kết quả âm tính có số liệu** + related work. Đó vẫn là một kết quả khoa học hợp lệ.

### 1b.2 Bài ② thật sự nói gì (đã đối chiếu với `arXiv:2610.02236v2`)

- Probe của GPX chạy **một lần cho mỗi file** trên tiền tố ≤ 16 KiB (median 31,6 µs trên Silesia). Nó **không** phải bộ phát hiện "chunk khó nén / chuyển vùng" như tài liệu gốc mô tả. Mục đích của nó: tìm **cấu trúc có chu kỳ** (stride-2 cho dữ liệu 16-bit, chuyển vị cột cho bảng bản ghi cố định, BF16, mã x86) để chọn **biến đổi khả nghịch** rồi mới nén.
- Với văn bản/ngẫu nhiên/zip: probe trả về **Identity** (không làm gì). Lợi ích bằng 0 hoặc +4 byte.
- Lợi ích tập trung ở dữ liệu có cấu trúc nhị phân: Silesia-12 tổng −3,29% so với Zstd L9, nhưng chỉ nhờ 4/12 file (mr, x-ray, sao, ooffice); SimpleITK (exe) −14,1%; trọng số BF16 −10,6%; Canterbury ≈ 0; enwik8 0%.
- **Bypass entropy theo từng chunk 32 KiB (`ChunkGate`) là thiết kế của nhóm**, không phải của GPX. Trong báo cáo ghi rõ như vậy.
- Bài này **ghi nhận chính thức** cả kết quả âm tính (thuế delimiter trên văn bản, Track A chậm hơn L9 khi W ≥ 2). Dùng làm mẫu trình bày trung thực.

### 1b.3 Thành phần ② nào giữ, nào bỏ

| Thành phần của ② | Quyết định | Lý do |
|---|---|---|
| Probe cấu trúc cấp file: tương quan lag-k `r_k`, entropy hiệu lag-p `ΔH_p = H0(B) − H0(Δ_p B mod 256)`, tiền tố 16 KiB | **Giữ (FileProbe)** | Rẻ, chạy 1 lần/file hoặc mỗi vùng; entropy hiệu tránh thiên lệch mẫu nhỏ (Miller–Madow) mà entropy thô trên mẫu 2 KiB mắc phải. |
| Thoát nhanh Identity (`r_1 ≥ 0,60`, `H ≈ 8`) | **Giữ** | Giữ sẵn trong `FileProbe` (chạy độc lập khi `T1=off`), phối hợp với `ChunkGate` khi `T1=on`. |
| Biến đổi: Stride-2, Columnar(p), BF16_Ortho (Go thuần, scalar) | **Thử (②-lite)** | Có thể giảm 10–14% byte trên file có cấu trúc; phải đo tốc độ trong Go. |
| Biến đổi BCJ x86 (E8/E9 → địa chỉ tuyệt đối) | **Stretch** | Lợi lớn cho file thực thi nhưng thêm độ phức tạp; làm sau cùng. |
| In-flight MDL gating | **Giữ dạng đơn giản** | Với K chunk đầu mỗi vùng, nén cả có/không biến đổi, giữ cái nhỏ hơn. Đảm bảo "không tệ hơn không biến đổi". |
| Track A: beam search + `ZSTD_compressSequences` + AVX2 | **Bỏ** | Cần libzstd (cgo, vi phạm quy tắc §0.7), AVX2, +33% chi phí, lợi chỉ −0,25% trên Silesia. |
| GPU / PagedAttention / KV cache / skippable frame | **Bỏ** | Ngoài phạm vi truyền file. |

### 1b.4 Cổng Go/No-Go cho ②-lite (đánh giá ở cuối Phase 4)

Giữ ②-lite **chỉ khi tất cả** các điều kiện sau đúng (đo trên "structured set" và "control set", ≥ 10 lượt, median + 95% CI):

1. Giảm byte trên dây ≥ **5%** (median) trên structured set, ở cùng codec và cùng mức mạng.
2. Hồi quy ≤ **0,5%** trên control set (text, log, random, zip, CSV chữ).
3. **0 phân loại nhầm** trên điều khiển đối kháng: toàn số 0, ngẫu nhiên, văn bản bị xáo trộn, file < 1 KiB.
4. Tốc độ biến đổi + nghịch đảo ≥ **320 MB/s/luồng** trong Go (≥ 5× tốc độ dây ở 500 Mbps = 62,5 MB/s → 5 × 62,5 = 312,5, làm tròn lên 320).
5. Thời gian đầu-cuối trên structured set **không tệ hơn** cấu hình core ở mọi mức mạng 1–500 Mbps.
6. Round-trip + Resume vẫn pass 100%, `go test -race` sạch.

Không đạt bất kỳ điều kiện nào → **No-Go**: tắt bằng cờ mặc định, giữ mã trên nhánh riêng, ghi kết quả vào báo cáo.

### 1b.5 Kiến trúc kết hợp: hai quyết định tách biệt

```
        ┌────────── Quyết định 1: BIẾN ĐỔI (chỉ phụ thuộc DỮ LIỆU, bền vững theo vùng) ── ② ──┐
Chunk ─►│ FileProbe (đầu file, mỗi 4 MiB; re-probe sớm nếu ChunkGate bật & báo ΔH lớn)         │
        │   → {id, stride2, columnar(p), bf16}                                                 │
        └──────────────────────────────────────────────────────────────────────────────────────┘
          │ dữ liệu đã biến đổi (nếu ②-lite bật; nếu tắt thì đi thẳng)
          ▼
        [ChunkGate nếu T1=on] ─► Quyết định 2: CODEC (DỮ LIỆU + MẠNG) ── ⑤ + ④ ──► encode ─► encrypt ─► send
                                  cost model dùng B_eff từ NetEstimator (④)
```

- Biến đổi **không** phụ thuộc băng thông; codec **có**. Tách ra để không bùng nổ không gian quyết định.
- Cost model coi cặp `(biến đổi, codec)` là một đơn vị khi đo `v_enc`, `v_dec`, `r` (thời gian biến đổi nằm trong `v_enc`/`v_dec`). Tiến hóa chiều bucket theo từng phase: Phase 1 dùng 1 bucket mặc định → Phase 3 mở thành `(H × L)` → Phase 4 thêm chiều `xform`.
- Quyết định biến đổi có **hysteresis theo vùng** (≥ 4 MiB), không đổi từng chunk. Re-probe ở ranh giới 4 MiB hoạt động độc lập cả khi `ChunkGate` tắt (cấu hình ablation #6).

### 1b.6 Kế hoạch theo tuần (4 tuần) và điểm cắt

> Điền **Người phụ trách** và **Hạn chốt** cụ thể trước khi bắt đầu Tuần 1. Nếu quỹ thời gian thực tế < 4 tuần, mặc định **cắt ②-lite ngay từ đầu** (chỉ có lợi rõ trên file nhị phân có cấu trúc như WAV/exe/BF16, ít gặp hơn khi dùng `croc` hằng ngày).

| Tuần | Hạn chốt | Phụ trách | Nội dung | Sản phẩm kiểm tra được | Điểm cắt |
|---|---|---|---|---|---|
| 1 | _(TBD)_ | _(TBD)_ | Phase 0 (harness, dataset, proxy có RTT/jitter/loss, chẩn đoán 0,92×, số liệu gốc) + bắt đầu Phase 1 | CSV baseline `croc-orig`, `croc-v1`; `dataflow.md` | Không có harness → không làm tiếp |
| 2 | _(TBD)_ | _(TBD)_ | Hoàn tất Phase 1 (codec ladder + cost model có `v_crypt`) + Phase 2 (NetEstimator) | `#3 (+⑤)`, `#4 (core)` chạy được, test tương thích/Resume pass | **Cuối tuần 2 chưa xong Phase 2 → hủy ②-lite** |
| 3 | _(TBD)_ | _(TBD)_ | Phase 3 (ChunkGate vs "thử s2") + **Phase 4 (②-lite) + quyết định Go/No-Go** | Báo cáo Go/No-Go có số liệu | Phase 4 quá 4 ngày không có FileProbe+Stride-2 chạy được → No-Go |
| 4 | _(TBD)_ | _(TBD)_ | Phase 6: benchmark đầy đủ (mạng giả lập + Wi-Fi/LAN thật), biểu đồ, báo cáo, slide | Báo cáo + slide | Phase 5 (bandit/Oracle/ACK/super-chunk) chỉ làm nếu còn ≥ 3 ngày |

## 2. Quyết định thiết kế đã chốt (khác tài liệu gốc ở những chỗ in đậm)

### 2.1 Kiến trúc 3 tầng, nhưng **làm theo thứ tự giá trị, không theo thứ tự bài báo**

```
Đường core (XFORM=off):
Chunk 32 KiB ─► ([T1 ChunkGate] — TÙY CHỌN, `off` ở cấu hình core #4) ─► [T3 Cost model chọn codec] ─► encode ─► [1B hdr + payload] ─► encrypt ─► TCP (mỗi luồng / hàng đợi)
                                         ▲
                           [T2 Network estimator] (cập nhật định kỳ, atomic snapshot)
```

*(Khi `CROC_ADAPT_XFORM=on`, lớp `FileProbe + xform` của ②-lite đứng trước `ChunkGate` như §1b.5. **Cảnh báo kiến trúc:** Không mặc định `croc` có hàng đợi `send queue` tách riêng giữa `encode` và `TCP` — trong kiến trúc điển hình của `croc`, mỗi kết nối TCP chạy một goroutine tuần tự `đọc → nén → mã hóa → Write()`. Phải xác minh đường đi thật trong `docs/dataflow.md` ở Phase 0 trước khi viết T2/T3.)*

- **T3 (Cost model + codec ladder) làm TRƯỚC.** Đây là phần mang lại lợi ích lớn nhất và là nền cho các tầng còn lại.
- **T2 (Network estimator) làm thứ hai.** Khắc phục ước lượng băng thông sai trên mạng chậm/biến động.
- **T1 (`ChunkGate`) làm thứ ba**, và chỉ giữ nếu benchmark cho thấy nó thắng "dùng chính `s2` làm probe" (xem §2.5 & Phase 3).
- Bandit/ε-greedy, Kalman, ACK từ receiver, Oracle: **giai đoạn mở rộng (Phase 5)**, chỉ làm khi các phần trên đã ổn.

### 2.2 Codec ladder

| ID | Codec | Ghi chú |
|---|---|---|
| `0x00` | raw | không nén |
| `0x01` | s2 | siêu nhanh |
| `0x02` | zstd `SpeedFastest` | |
| `0x03` | zstd `SpeedDefault` | |
| `0x04` | zstd `SpeedBetterCompression` | **Kiểm tra level thực tế của thư viện** (klauspost map "Better" ≈ level 7, không phải 6; sửa tài liệu cho khớp). |
| `0x05` | zstd `SpeedBestCompression` | **Thêm mới, chỉ bật ở mạng chậm** (< ~10 Mbps). Tại 1 Mbps (~125 KB/s) CPU gần như "miễn phí", nên nén mạnh nhất là hợp lý. |
| `0x06` | huffman (gốc) | chỉ để làm mốc đối chứng / tương thích, không để bộ chọn tự chọn |

Overhead thực tế/chunk = 1 byte header của ta + **header frame zstd (~10–15 byte)**. Tài liệu gốc ghi "1 byte" là chưa chính xác; vẫn <0,05%, nhưng báo cáo phải ghi đúng. Tắt checksum frame (`WithEncoderCRC(false)`) vì `croc` đã có xác thực/mã hóa.

### 2.3 Hàm mục tiêu: **dùng nút cổ chai và tính cả chi phí mã hóa**

Tài liệu gốc cộng `T_enc + T_wire + T_dec` cho mỗi chunk và bỏ sót chi phí mã hóa. Trong `croc`, mỗi chunk được **mã hóa sau khi nén** (`compress → encrypt → send`, nhận về `recv → decrypt → decompress`), nên nén còn giúp giảm luôn số byte phải mã hóa (ở 500 Mbps bản benchmark cũ cho thấy file không nén được chạm trần CPU quanh 45–48 MB/s). Hơn nữa, vì `croc` chạy song song nhiều luồng và tận dụng bộ đệm TCP, thông lượng đầu-cuối bị chi phối bởi **giai đoạn chậm nhất** thay vì tổng độ trễ một chunk.

Với mỗi codec `c` (tính theo byte dữ liệu gốc/giây):

```
rate_send(c) = W_enc / (1/v_enc(c) + r(c)/v_crypt_enc)   // raw: 1/v_enc = 0, r = 1 → W_enc * v_crypt_enc
rate_wire(c) = B_eff / r(c)                              // tốc độ đẩy "byte gốc" qua dây (r = nén/gốc)
rate_recv(c) = W_dec / (r(c)/v_crypt_dec + 1/v_dec(c))   // raw: 1/v_dec = 0, r = 1 → W_dec * v_crypt_dec

rate(c)      = min( rate_send(c), rate_wire(c), rate_recv(c) )
chọn  c*     = argmax rate(c)
```

- `W_enc = min(số kết nối/worker nén song song, số core rảnh ước lượng)`, tối thiểu 1. Nếu `dataflow.md` xác nhận mỗi kết nối tự nén tuần tự (mặc định 4 kết nối) thì dùng số kết nối đang hoạt động (không lấy `runtime.NumCPU()-1` vốn có thể lớn hơn số luồng thực tế). `W_dec` (số luồng/core giải nén phía nhận) **sender không tự biết**: receiver báo `NumCPU` và số kết nối trong gói echo ở handshake (§3.1).
- `v_crypt_enc`, `v_crypt_dec` đo sẵn một lần trong micro-benchmark Phase 1 (tương ứng đúng thuật toán mã hóa của `croc`, ví dụ AES-GCM) để đưa vào bảng hằng số theo máy.
- `v_dec` **phía gửi không đo được**. Giai đoạn đầu dùng bảng hằng số theo codec (đo sẵn trên máy nhóm, zstd/s2 giải nén nhanh hơn nén nhiều). Giai đoạn mở rộng: receiver báo lại `v_dec` trong ACK.
- Thêm **tie-break**: nếu hai codec chênh `rate` < 3%, chọn codec nhẹ CPU hơn.
- Có **hysteresis**: chỉ đổi codec khi lợi ≥ 5% so với codec đang dùng cho bucket đó, tránh dao động.
- **Giới hạn đã biết:** `argmax` chọn 1 codec duy nhất + hysteresis 5% có thể hơi dưới tối ưu tại điểm cân bằng CPU ≈ mạng (nơi xen kẽ 2 codec theo tỉ lệ, ví dụ 60% `zstd-3` + 40% `s2`, cho thông lượng cao hơn). Chấp nhận giới hạn này ở bản core để giữ bộ điều khiển đơn giản/ổn định; chỉ xem xét cơ chế pha trộn (time-sharing) ở Phase 5 nếu đo Oracle cho thấy Regret > 5%.

### 2.4 Ước lượng băng thông (T2): **đo theo cửa sổ + `link_limited` trước, ACK sau**

Vấn đề thật: `time.Since(t0)` quanh một lệnh `conn.Write` đơn lẻ bị TCP send buffer che → tưởng mạng nhanh.

Thứ tự triển khai:

1. **Đo ở nơi ghi socket theo cửa sổ byte**, không theo từng chunk: tổng hợp `B_obs = total_bytes_written / elapsed` trên **toàn bộ kết nối song song** của `croc` (mặc định 4 luồng) với cửa sổ đủ lớn (`elapsed ≥ 100 ms` và `total_bytes_written ≥ 256 KiB` hoặc ít nhất 2× mức đệm ước tính).
2. **Cờ `link_limited` (chống vòng phản hồi nén chậm ↔ tưởng mạng chậm):** chỉ coi `B_obs` là dung lượng mạng khi đường truyền thực sự là nút cổ chai:
   - *Nếu `croc` chạy mỗi kết nối một goroutine tuần tự (không có hàng đợi riêng):* đo **tỉ lệ thời gian bị chặn trong `Write()` trung bình theo kết nối** (`write_block_ratio = mean_over_conns( sum(write_dur_conn) / wall_elapsed )`, luôn nằm trong [0, 1]; không cộng dồn các kết nối). Coi là `link_limited` khi `write_block_ratio ≥ 0,50` trong cửa sổ đo.
   - *Nếu có tách hàng đợi giữa worker nén và writer:* coi là `link_limited` khi hàng đợi **không rỗng** trong suốt cửa sổ.
   - Khi `link_limited == false` (sender bị giới hạn bởi CPU nén/mã hóa), `B_obs` chỉ là **cận dưới**: chỉ được dùng để nâng `B_eff` nếu `B_obs > B_eff`, **tuyệt đối không kéo `B_eff` xuống**.
3. **Giữ nguyên TCP send buffer mặc định của hệ điều hành.** **Không** thu nhỏ `SetWriteBuffer` xuống 16–32 KiB: trên mạng có độ trễ thật (ví dụ RTT 100 ms qua relay), buffer 32 KiB sẽ bóp thông lượng mỗi luồng xuống còn ~`32 KiB / 0,1 s ≈ 2,6 Mbps` (~10 Mbps cho 4 luồng), trong khi proxy cục bộ RTT ≈ 0 sẽ không phát hiện ra lỗi này. Chỉ xem xét tinh chỉnh buffer nếu đã đo trên môi trường có RTT 20–100 ms **thật ở mức gói** (xem Phase 0: proxy TCP ở user-space không tạo được RTT end-to-end thật cho kết nối sender↔proxy, vì ACK vẫn về ngay từ proxy).
4. **Chiến lược khởi động & file nhỏ (cold-start):** Với file nhỏ (ví dụ 256 KiB = 8 chunk), cửa sổ đo chưa kịp ra mẫu tin cậy trước khi truyền xong nên quyết định gần như phụ thuộc hoàn toàn vào **prior**:
   - Dùng tín hiệu sẵn có lúc bắt tay (LAN trực tiếp vs qua relay, kèm RTT đo được trong pha bắt tay PAKE/relay nếu lấy được dễ dàng) để chọn prior bảo thủ: LAN trực tiếp ≈ 100 Mbps, relay RTT thấp ≈ 20 Mbps, relay RTT cao / mặc định không rõ ≈ 10 Mbps.
   - Khi chưa có mẫu mạng tin cậy trên dữ liệu nén được, **lệch an toàn về phía nén nhẹ/trung bình** (`s2` hoặc `zstd-default`), vì chi phí sai lầm không đối xứng: nén nhầm trên mạng nhanh chỉ tốn thêm rất ít thời gian CPU, còn gửi `raw` nhầm trên mạng 1 Mbps làm chậm gấp 3–5×.
5. **Cập nhật mượt bằng EWMA:** hệ số α = 0,2–0,3 (có thể dùng bất đối xứng: giảm nhanh α_down ≈ 0,35 khi mạng tụt, tăng chậm α_up ≈ 0,15 để tránh dao động).
6. *(Giai đoạn mở rộng — Phase 5)* **ACK từ receiver** `(wire_bytes, ts, v_dec)` để đo end-to-end qua relay. Chỉ làm nếu bước 1–5 không sửa được bài test 1 Mbps / mạng biến động (hoặc khi chặng relay→receiver là nút cổ chai). Chú ý: ở 1 Mbps, 100 ms chỉ ≈ 12 KB (**nhỏ hơn 1 chunk**) → gom ACK theo byte (≥ 64 KiB) chứ không chỉ theo thời gian. Thay Kalman bằng EWMA trước; chỉ nâng cấp nếu số liệu chứng minh cần.

> Lưu ý: ở đường đi qua relay, đo phía gửi phản ánh chặng sender→relay là chính. Nếu chặng relay→receiver mới là nút cổ chai, số đo phía gửi sẽ lệch → đây chính là lý do chính để bật ACK ở Phase 5.

### 2.5 Probe (T1): giữ nhẹ, đừng thổi phồng

> Theo §1b, T1 tách thành **`ChunkGate`** (bypass entropy rẻ trên mỗi chunk, thiết kế của nhóm, mục này) và **`FileProbe`** (phát hiện cấu trúc theo file/vùng, lấy cảm hứng từ ②, Phase 4).

- Mẫu 4 lát × 512 B, tính trong một vòng: entropy `H`, số byte phân biệt `U`, tỉ lệ trùng hash 4-byte `L`. Bảng tần suất/hash đặt trên stack.
- **Cảnh báo thống kê:** entropy tính trên mẫu 2 KiB của dữ liệu ngẫu nhiên chỉ ≈ 7,90 bit (thiên lệch do mẫu nhỏ), nên ngưỡng 7,85 rất sát. **Phải hiệu chỉnh ngưỡng bằng dữ liệu thật** (random, zip, jpg, mp4, text, log, code, Silesia) và vẽ phân phối `H`, `L`, không dùng số trong tài liệu gốc như chân lý.
- `L` đo trên mẫu rời rạc sẽ **đánh giá thấp** độ lặp thật (match nằm ngoài lát cắt). Dùng `L` để *loại trừ* (bypass), đừng dùng để *dự đoán tỉ lệ nén*.
- **Bucket theo 2 chiều (`H` × `L`)**, không chỉ `H`. Hai chunk cùng `H ≈ 5` có thể nén 2× hoặc 20× tùy độ lặp.
- Entropy/KL từ `dolev2016.pdf` dùng làm **tín hiệu phát hiện chuyển vùng** (`ΔH`), là tùy chọn.
- Đối chứng bắt buộc (E-probe): so sánh "Probe → bypass" với "thử `s2` rồi bỏ nếu `r > 0,97`" về CPU và thời gian. `s2` của klauspost đã có đường tắt cho dữ liệu khó nén; nếu chênh lệch không đáng kể thì **bỏ Probe, giữ cách đơn giản hơn**.

### 2.6 Ước lượng `r`, `v_enc` theo codec: tối thiểu (core, Phase 1) và nâng cao (Phase 5)

**Tối thiểu bắt buộc ở core (Phase 1):** cost model cần `r(c)` và `v_enc(c)` phản ánh **dữ liệu đang gửi**, nếu chỉ dùng hằng số prior thì không thể phân biệt text với random và sẽ tệ hơn `adaptive v1` (v1 đo thật từng chunk). Vì vậy core phải có: (1) EMA `(r, v_enc)` cho codec vừa dùng, cập nhật sau mỗi chunk (γ = 0,2); (2) **lấy mẫu luân phiên**: cứ mỗi `N=16` chunk, nén thêm chunk đó bằng 1 codec ứng viên kế tiếp (round-robin trong các codec còn hợp lý theo `B_eff`) để làm mới EMA của codec không được chọn; chi phí ≈ `1/N` thời gian nén, đo bằng benchmark (nếu vượt ngân sách §1 thì tăng `N`). Dùng 1 bucket mặc định.

**Nâng cao (Phase 5, bandit/thăm dò bóng):** các mục sau thay cho cơ chế round-robin ở trên.

- Mỗi bucket giữ EMA `(r, v_enc)` cho từng codec (γ = 0,2). **Ô chưa có mẫu thì không được chia cho 0**: khởi tạo từ bảng prior hằng số theo codec và bucket.
- Chỉ thăm dò khi: bucket mới, hoặc `|r_thực − r_dự_đoán|` vượt ngưỡng liên tục. Tránh ε cố định vì mỗi lần thăm dò codec tệ tốn trọn một chunk.
- Ưu tiên **thăm dò bóng (shadow evaluation)** ở goroutine nền với chunk đã xong, chỉ khi CPU còn rảnh; không đưa chi phí này lên đường găng.
- Cập nhật `v_enc` bằng thời gian đo **trong worker** (không đo qua channel/scheduler) và loại các mẫu bị nhiễu (GC pause, preempt).

### 2.7 Chunk và cửa sổ nén

- Giữ **32 KiB cố định trong phiên** để bảo toàn Resume.
- Nén độc lập từng chunk 32 KiB làm giảm tỉ lệ nén (không có lịch sử). Ở mạng chậm đây có thể lớn hơn cả lợi ích của việc chọn codec.
- **Thí nghiệm E-window (mở rộng, *ngoại lệ có kiểm soát của quy tắc §0.4*):** "super-chunk" 256 KiB–1 MiB nén một frame, đơn vị Resume = super-chunk, chỉ bật khi `B_eff < 10 Mbps` **và** cả hai bên là v2 (đã echo ở handshake); offset gốc theo byte vẫn phải quy đổi được để tương thích Resume với `croc` gốc. Đo lợi ích tỉ lệ nén vs. chi phí Resume/độ trễ. Chỉ giữ nếu thắng rõ.
- Không dùng "chunk trước làm dictionary" nếu nó buộc giải nén tuần tự (phá song song và Resume).

---

## 3. Giao thức & tương thích

1. **Handshake:** sender thêm trường tùy chọn `AdaptiveCodecVersion=2` vào metadata. **Receiver phải echo lại** `AdaptiveCodecVersion` mới bật. Gói echo chứa thêm `NumCPU` và số kết nối của receiver (để sender tính `W_dec`, §2.3). Không có echo (receiver cũ) → sender chạy đúng đường `croc` gốc. Receiver cũ bỏ qua trường lạ — **xác minh trong mã thật** rằng bộ giải mã metadata không lỗi khi gặp trường lạ. Chiều ngược lại (sender `croc` gốc + receiver v2): sender không gửi trường `AdaptiveCodecVersion` nên receiver v2 phải tự rơi về đường giải mã gốc (kiểm thử ở §7).
2. **Khung chunk:** `[1B CodecID][payload]`; `chunk_index`/offset giữ nguyên. Khi ②-lite bật, bit cao của `CodecID` (`0x80`) báo có biến đổi, theo sau là `[1B TransformID][1B Param]` rồi mới tới payload (+2 byte chỉ trên chunk có biến đổi). `TransformID`: `0`=identity, `1`=stride2, `2`=columnar(p), `3`=bf16_ortho, `4`=bcj_x86 (stretch). Receiver gặp `TransformID` lạ → hủy phiên có lỗi rõ ràng. Với columnar(p) và p không chia hết 32768, quy ước `phase=(p-(offset%p))%p`: bố cục chunk là `[head phase byte][các cột][đuôi dư]`, receiver suy ra từ offset của chunk nên không cần gửi thêm.
3. **Receiver gặp CodecID lạ** → lỗi rõ ràng, hủy phiên, không ghi file hỏng.
4. **Nén rồi mới mã hóa** (như `croc` hiện tại). Ghi chú trong báo cáo: độ dài sau nén có thể rò rỉ thông tin (lớp tấn công CRIME/BREACH); `croc` gốc đã có đặc điểm này nên không phải hồi quy, nhưng nên nêu.
5. Fallback an toàn: nếu `len(out) >= len(raw) - 64` → gửi raw (đã có trong pseudocode gốc).

---

## 4. Cấu trúc mã đề xuất

```
src/adapt/
  codec.go        // CodecID, encode/decode, sync.Pool cho zstd.Encoder/Decoder, s2
  costmodel.go    // rate(c), chọn c*, hysteresis, tie-break
  netest.go       // ước lượng băng thông, link_limited, EWMA, atomic snapshot
  probe.go        // (T1) ChunkGate: ProbeFeatures, bucket 2 chiều
  fileprobe.go    // (②-lite) r_k, ΔH_p, chọn biến đổi theo file/vùng
  xform.go        // (②-lite) stride2, columnar(p), bf16_ortho + nghịch đảo (+ bcj_x86 nếu làm)
  stats.go        // EMA theo bucket, bảng prior
  controller.go   // ProcessChunk(): ghép các tầng, đọc cờ cấu hình
  oracle.go       // chế độ đo offline (build tag: bench)
  *_test.go
bench/
  gen/            // sinh dữ liệu (text, log, random, zip-like, mixed nhiều đoạn)
  run.go|ps1      // chạy ma trận (ưu tiên Go để chạy chuẩn trên Windows/Linux), ghi CSV
  analyze.py      // median, 95% CI, vẽ biểu đồ
docs/
  dataflow.md  decisions.md  results.md
```

---

## 5. Lộ trình (có tiêu chí hoàn thành)

### Phase 0 — Nền tảng & harness (ưu tiên số 1)
- [ ] Vẽ dataflow thật của chunk trong `croc` (`docs/dataflow.md`), **xác minh cụ thể có hay không hàng đợi riêng giữa encode và TCP**, số goroutine mặc định, và vị trí của bước mã hóa.
- [ ] Tái lập số liệu `croc` gốc và `adaptive v1` bằng harness mới, **trước khi sửa gì**. **Chẩn đoán riêng ô `0,92×` (file hỗn hợp & file nhỏ @ 1 Mbps)** với ≥ 10 lượt đo và `CROC_ADAPT_LOG=1` để xác định đó là nhiễu thống kê (3 lượt cũ) hay lỗi chọn codec thực sự (đối chiếu chỉ số byte trên dây = `1,07`).
- [ ] Sinh dataset: text/code thật (Silesia, repo mã), log, `.zip`/`.jpg`/`.mp4`, random, mixed (`Text→Zip→Log→Random→Code`), file nhỏ 256 KiB/1 MiB/4 MiB.
- [ ] Giả lập mạng phù hợp môi trường **Windows**: dùng **proxy TCP** hiện có cho **băng thông** (tĩnh 1/10/50/500 Mbps + động `50→1→50`) — proxy ở user-space chỉ mô phỏng đúng băng thông trên dây. **RTT, jitter, packet loss thật ở mức gói** (cần cho kiểm chứng hiệu ứng send buffer/BDP và mạng thật) phải dùng công cụ mức gói: **Clumsy (WinDivert)** trên Windows, hoặc `tc`/`netem` nếu chạy croc trong WSL2/VM Linux. Không dùng proxy trễ-byte để kết luận về send buffer/BDP.
- [ ] Thiết kế harness chạy **xen kẽ các cấu hình theo từng vòng (interleaved rounds)** để loại bỏ trôi nhiệt độ/tải nền; tắt tiến trình nền, ghi CPU/OS/Go version, `GOMAXPROCS`; tính 95% CI cho tỉ số bằng **bootstrap**.
- **Xong khi:** một lệnh chạy được ma trận và xuất CSV; SHA-256 pass 100%; có kết luận chẩn đoán rõ về ô 1 Mbps của v1.

### Phase 1 — Codec ladder + cost model (T3)
- [ ] `codec.go` với 6 mức (`0x00`..`0x05` + `0x06` huffman đối chứng), pool encoder/decoder, không cấp phát heap ở hot path.
- [ ] Micro-benchmark `v_enc`, `v_dec`, `r` của từng codec **và `v_crypt_enc`, `v_crypt_dec`** của tầng mã hóa `croc` trên từng loại dữ liệu → điền bảng prior.
- [ ] **Bộ ước lượng tối thiểu (§2.6):** EMA `(r, v_enc)` theo codec + lấy mẫu luân phiên mỗi `N=16` chunk; đo chi phí của nó so với ngân sách §1.
- [ ] `costmodel.go` theo §2.3 (có `v_crypt`) với băng thông cố định lấy từ `CROC_ADAPT_BW` (khi benchmark ablation `#3`, đặt bằng **đúng băng thông thật của proxy** để làm mốc "ước lượng băng thông hoàn hảo").
- [ ] Handshake + framing + fallback (§3), test với receiver `croc` gốc.
- **Xong khi:** thắng hoặc hòa `adaptive v1` ở file dễ nén; không tụt ở file không nén được.

### Phase 2 — Network estimator (T2)
- [ ] `netest.go` theo §2.4 bước 1–5 (`write_block_ratio` / `link_limited`, prior theo kết nối/RTT bắt tay, EWMA); unit test với nguồn ghi giả lập có buffer và RTT > 0.
- [ ] Test riêng: file nhỏ @ 1 Mbps, mạng động `50→1→50`, và kịch bản có RTT 50–100 ms **thật ở mức gói** (Clumsy/netem, xem Phase 0) để xác nhận không tụt băng thông do buffer.
- **Xong khi:** ô "file nhỏ @ 1 Mbps" ≥ 1,0× `croc` gốc, hội tụ < 0,5 s khi đổi băng thông, và `#4 (core)` tiến sát `#3 (+⑤)` trên mạng tĩnh. Nếu chưa đạt thì mới làm ACK (§2.4 bước 6).

### Phase 3 — Probe (T1) và so sánh với phương án đơn giản
- [ ] Hiệu chỉnh ngưỡng bằng dữ liệu; bucket 2 chiều.
- [ ] E-probe (§2.5): quyết định giữ hay bỏ.
- **Xong khi:** file hỗn hợp ≥ 1,0× ở mọi mức mạng, **hoặc** có kết luận có số liệu rằng Probe không đáng giữ.

### Phase 4 — ②-lite: FileProbe + biến đổi khả nghịch (CÓ CỔNG Go/No-Go)

Điều kiện vào: Phase 2 đã xong và pass test. Không đạt → bỏ qua Phase này.

- [ ] **4.1 Structured set & control set.** Structured: file thực thi (Go/ELF/PE), WAV 16-bit stereo, `safetensors` BF16 (model nhỏ 16–50 MB), bảng nhị phân bản ghi cố định (28/32 B, sinh + thật), nếu có thì `mr`, `x-ray`, `sao`, `ooffice` của Silesia. Control: text, log, CSV chữ, zip, jpg/mp4, random, all-zeros, permuted text, file < 1 KiB.
- [ ] **4.2 `fileprobe.go`.** Tiền tố `M=min(N,16384)`. Tính `r_1`, `r_k` (k=2..64), `H0`, `ΔH_p` bằng **một histogram** cho lag-p. Điểm khởi đầu từ bài báo: `N<1024` hoặc `r_1≥0,60` → identity; chọn `p*` có `ΔH_p` lớn nhất với harmonic gating (hệ số 1,05); chỉ nhận nếu `ΔH_{p*} ≥ max(0,10; 255/(M·ln2))` bit/byte. **Hiệu chỉnh lại toàn bộ ngưỡng** trên dữ liệu của nhóm (ngưỡng của bài được tinh chỉnh trên Silesia). Ngân sách: ≤ 500 µs/lần chạy.
- [ ] **4.3 `xform.go` (Go thuần, scalar, song ánh).** Stride-2 (tách byte chẵn/lẻ). Columnar(p) (chuyển vị bản ghi p byte trong chunk theo quy ước §3). BF16_Ortho: `E=(w>>7)&0xFF`, `SM=((w>>15)<<7)|(w&0x7F)` (kiểm lại song ánh bằng property test). Mỗi biến đổi kèm hàm nghịch đảo; **fuzz + property test round-trip** trên mọi độ dài (0…32 KiB+1), cả khi độ dài lẻ.
- [ ] **4.4 Cổng in-flight đơn giản.** Khi FileProbe chọn biến đổi, với `K=4` chunk đầu của vùng nén cả hai cách (có/không biến đổi) với codec đang được chọn; giữ biến đổi chỉ khi tiết kiệm ≥ 3%. Quyết định bền vững cho cả vùng (≥ 4 MiB), re-probe ở ranh giới vùng 4 MiB (hoặc sớm hơn nếu `ChunkGate` đang bật và báo `ΔH` lớn kéo dài).
- [ ] **4.5 Tích hợp cost model.** Cặp `(xform, codec)` là một ứng viên; bucket có chiều `xform`; thời gian biến đổi tính vào `v_enc`/`v_dec`. Cờ `CROC_ADAPT_XFORM=on|off`.
- [ ] **4.6 Giao thức.** Cờ `0x80` trong `CodecID` + `[TransformID][Param]` (§3). Test v2↔croc gốc vẫn fallback; test Resume ngắt giữa vùng có biến đổi.
- [ ] **4.7 Stretch:** `bcj_x86` (chỉ lọc CALL/JMP `E8/E9` trên phần `.text` ước lượng). Chỉ làm nếu 4.1–4.6 đã Go và còn thời gian.
- [ ] **4.8 Đánh giá Go/No-Go** theo §1b.4 và ghi vào `docs/decisions.md` (kèm bảng số liệu, kể cả khi No-Go).

### Phase 5 — Mở rộng (làm nếu còn ≥ 3 ngày)
- [ ] Bandit/thăm dò bóng (§2.6), Oracle + Regret, E-window (§2.7), ACK + Kalman.

### Phase 6 — Benchmark & báo cáo
- [ ] Ablation tối thiểu **5 cấu hình bắt buộc** (`#1–#5` ở §6; thêm `#6` nếu ②-lite Go và `#7 Oracle` nếu làm Phase 5), chạy xen kẽ theo vòng trên mạng giả lập + Wi-Fi/LAN thật giữa 2 máy.
- [ ] Biểu đồ: thông lượng, byte trên dây, thời gian thích ứng khi đổi vùng/đổi băng thông (và Regret nếu làm Phase 5).
- [ ] Trong báo cáo, mô tả trung thực mức độ "lấy cảm hứng" từ từng bài (xem §8).

> **Ngân sách thực tế:** 5–6 cấu hình × ~8 tập dữ liệu × 5 điều kiện mạng × 10 lượt ≈ 2.000–2.400 lượt; ở 1 Mbps mỗi lượt có thể tới hàng chục giây. Tính tổng thời gian chạy trước, thu hẹp ma trận (ví dụ file nhỏ cho mạng chậm, file lớn cho mạng nhanh) để khỏi cạn thời gian tuần cuối.

---

## 6. Cờ cấu hình (cho ablation)

| Cờ / biến môi trường | Ý nghĩa |
|---|---|
| `CROC_ADAPT=off\|v1\|v2` | tắt (gốc) / bản v1 / bản v2 — **mặc định `off`** (đúng quy tắc §0.2) |
| `CROC_ADAPT_T1=on\|off` | `ChunkGate` (bypass entropy + bucket 2 chiều theo chunk) |
| `CROC_ADAPT_T2=on\|off` | Network estimator (`off` = dùng băng thông cố định từ `CROC_ADAPT_BW`) |
| `CROC_ADAPT_BW=<mbps>` | băng thông cố định (Mbps) khi `CROC_ADAPT_T2=off` (dùng cho cấu hình `#3`) |
| `CROC_ADAPT_T3=on\|off` | Cost model đầy đủ (`off` = thang quy tắc cố định theo `B_eff`, chỉ để so sánh phụ; không thuộc 5 cấu hình bắt buộc) |
| `CROC_ADAPT_XFORM=on\|off` | ②-lite: `FileProbe` + biến đổi khả nghịch (mặc định `off` cho tới khi Go) |
| `CROC_ADAPT_FORCE=<codec>` | ép một codec (dùng cho micro-benchmark và Oracle) |
| `CROC_ADAPT_LOG=1` | log quyết định từng chunk ra CSV |

Cấu hình ablation (ghi rõ cờ cho từng cấu hình):

| # | Cấu hình | Cờ chạy tương ứng | Bài đóng góp / Mục đích đo | Trạng thái |
|---|---|---|---|---|
| 1 | `croc-orig` | `CROC_ADAPT=off` | mốc gốc | Bắt buộc |
| 2 | `croc-v1` | `CROC_ADAPT=v1` | bản adaptive hiện tại | Bắt buộc |
| 3 | `+⑤` (perfect-BW baseline) | `CROC_ADAPT=v2 T1=off T2=off T3=on XFORM=off BW=<băng thông thật của proxy>` | đo lợi ích thuần của ⑤ (cost model + ladder) khi biết đúng băng thông. **Chỉ chạy trên mạng giả lập** (biết băng thông thật); trên Wi-Fi/LAN thật không có "băng thông thật" nên bỏ #3, chỉ so #1, #2, #4, #5 | Bắt buộc (mạng giả lập) |
| 4 | `+⑤+④` = **core** | `CROC_ADAPT=v2 T1=off T2=on T3=on XFORM=off` | ⑤ + ④; chênh lệch `#4` vs `#3` đo trực tiếp chất lượng của T2 | Bắt buộc |
| 5 | `core + ChunkGate` | `CROC_ADAPT=v2 T1=on T2=on T3=on XFORM=off` | đo giá trị thêm của `ChunkGate` (thiết kế nhóm) | Bắt buộc |
| 6 | `core + ②-lite` | `CROC_ADAPT=v2 T1=off T2=on T3=on XFORM=on` | ⑤ + ④ + ② (tắt `T1` để cô lập đúng tác động của ②-lite) | Chỉ chạy nếu ②-lite Go |
| 7 | `Oracle` | `CROC_ADAPT=v2` + build tag `bench` (`oracle.go`) | cận lý thuyết & tính Regret | Tùy chọn (Phase 5) |

Bảng này cho phép trả lời trực tiếp 3 câu hỏi độc lập: (a) ⑤ đóng góp bao nhiêu (`#3` vs `#2`), (b) T2 ước lượng mạng sát băng thông thật đến đâu (`#4` vs `#3`), và (c) thêm ②-lite có làm dự án tốt hơn không (`#6` vs `#4` trên structured set và control set). *(Nếu cả `ChunkGate` ở Phase 3 lẫn `②-lite` ở Phase 4 đều được giữ, chạy bổ sung tổ hợp `T1=on XFORM=on` làm cấu hình cuối.)*

---

## 7. Kiểm thử bắt buộc

- **Đúng đắn:** round-trip mọi codec × mọi loại dữ liệu × kích thước biên (0 B, 1 B, 32 KiB−1, 32 KiB, 32 KiB+1, file 0 byte).
- **Tương thích:** v2↔gốc cả hai chiều; relay công cộng và LAN.
- **Resume:** ngắt kết nối giữa chừng ở nhiều vị trí (đầu/giữa/cuối, ngay ranh giới đổi codec), nối lại, kiểm hash.
- **Đồng thời:** `go test -race`; nhiều file/nhiều thư mục; 1 và 4 kết nối.
- **Hiệu năng hot path:** `go test -bench` + `-benchmem` cho `ProcessChunk` (mục tiêu 0 allocs/op).
- **②-lite (nếu bật):** property/fuzz test round-trip từng biến đổi (độ dài 0…32 KiB+1, độ dài lẻ, p∈{2,4,8,16,28,32,64}); điều khiển đối kháng (zeros, random, permuted text, < 1 KiB) phải ra `identity`; Resume ngắt giữa vùng có biến đổi.
- **Cô lập lỗi do controller:** khi `CROC_ADAPT_FORCE` đặt codec cố định, kết quả phải gần bằng chạy codec đó trực tiếp.

---

## 8. Quy tắc viết báo cáo (tránh bị bắt lỗi học thuật)

- **Bài ② (GPX, `arXiv:2610.02236v2`):** đã xác minh trực tiếp trên arXiv:
  - **`v1` (28/09/2026):** tóm tắt nói probe < 15 µs và biến đổi miền chạy trên GPU.
  - **`v2` (06/10/2026 — bản khớp mọi con số tài liệu này đang dùng):** tóm tắt nói kiến trúc "multi-tier", probe median **31,6 µs** (<0,05% overhead), biến đổi AVX2 SIMD, Track A xuất `.zst` chuẩn RFC 8878; tuy nhiên tiêu đề trên trang `abs` vẫn ghi *"An Adaptive **Heterogeneous** Architecture for High-Ratio, High-Throughput Lossless Compression"* (còn trong PDF ghi "Multi-Tier" — sai khác do chính tác giả để lại).
  - **`v3–v5` (12/10–16/11/2026):** tác giả đổi hướng sang GPU lossless compression và đổi tiêu đề khác.
  - **Quy tắc trích dẫn:** ghi rõ phiên bản **`arXiv:2610.02236v2`** kèm tiêu đề nguyên văn trên trang `abs` của `v2`. Chỉ mô tả phần nhóm thật sự cài (FileProbe + biến đổi khả nghịch + cổng in-flight đơn giản) là "lấy cảm hứng từ"; **không** nói đã cài beam search/Track A. `ChunkGate` là đóng góp của nhóm, không gán cho bài.
- **Bài ④ (Preprints.org 202601.1292.v1):** đã xác nhận tồn tại nhưng là **preprint chưa phản biện**, thực nghiệm so với gzip cố định, cài bằng PyMC + C++ (Brotli/LZMA). Dùng như "ý tưởng gợi hứng", không dùng làm bằng chứng mạnh. Kalman/EWMA của nhóm là **thiết kế của nhóm**, không phải của bài.
- **Bài ⑤ (CompressStreamDB, IEEE TKDE vol.36 no.9, 2024, DOI 10.1109/TKDE.2024.3377710):** đã xác nhận. Con số 3,84× / 68,0% / 68,7% khớp. Cost model của bài dành cho nén trong stream SQL; ta chỉ mượn **ý tưởng** chọn codec theo chi phí đầu-cuối. Có thể dẫn thêm bản ICDE 2023 (3,24×).
- Dùng từ **"lấy cảm hứng từ"**, không viết "triển khai theo bài X" nếu phần lõi của bài (ví dụ beam search/biến đổi miền của GPX) không được cài.
- Mọi kết luận về cải thiện phải kèm median + 95% CI hoặc độ lệch chuẩn, số lượt, và điều kiện máy/mạng. Báo cáo cả kết quả **không** cải thiện.

---

## 9. Rủi ro đã biết

| Rủi ro | Giảm thiểu |
|---|---|
| Đo băng thông sai ở mạng chậm/file nhỏ | §2.4 (cửa sổ byte + prior theo kết nối/RTT + lệch an toàn về nén); chẩn đoán lại 0,92× ở Phase 0 |
| Vòng phản hồi nén chậm ↔ tưởng mạng chậm | cờ `link_limited` (qua `write_block_ratio` hoặc độ đầy hàng đợi) |
| Bóp nghẹt băng thông ở mạng có RTT thật | giữ nguyên TCP send buffer mặc định; kiểm bằng RTT 20–100 ms thật ở mức gói (Clumsy/netem), không phải proxy trễ-byte |
| Chia cho 0 khi EMA chưa có mẫu | khởi tạo từ bảng prior |
| Dao động codec liên tục | hysteresis 5%, tie-break 3% |
| Overhead controller ở 500 Mbps | fast path không khóa; so với baseline `raw` |
| Ở 500 Mbps, CPU nén + mã hóa chạm trần | cost model tính cả `v_crypt` và được phép chọn `raw` hoặc `s2` (nếu `s2` giảm tải mã hóa hiệu quả hơn `raw`) |
| Receiver chậm hơn sender | bảng `v_dec` + `v_crypt_dec`, sau đó ACK báo `v_dec` |
| Quá sức trong thời gian đồ án | cắt Phase 5; hủy ②-lite nếu cuối tuần 2 chưa xong Phase 2, hoặc nếu giữa tuần 3 Phase 3 chưa xong (hoặc cắt ngay từ đầu nếu < 4 tuần); ưu tiên Phase 0–3 làm thật chắc. Lưu ý tuần 2 (Phase 1 + 2) và tuần 3 (Phase 3 + 4) đều rất dày |

---

## 10. Definition of Done

- [ ] Phase 0–2 hoàn tất (core ④+⑤) và Phase 3 có kết luận giữ hay bỏ `ChunkGate`, tiêu chí bắt buộc §1 đạt hoặc có giải trình có số liệu cho từng ô không đạt.
- [ ] Phase 4 có **quyết định Go/No-Go ghi lại với số liệu** (Go hay No-Go đều đạt yêu cầu; trừ khi đã chốt cắt ②-lite ngay từ đầu do thiếu thời gian và ghi lý do vào `docs/decisions.md`).
- [ ] `go vet`, `go test -race ./...` sạch; 0 allocs/op ở hot path.
- [ ] Tương thích ngược & Resume pass.
- [ ] Ablation tối thiểu 5 cấu hình bắt buộc (`#1–#5`, thêm `#6` nếu ②-lite Go và `#7 Oracle` nếu làm Phase 5) trên mạng giả lập; ít nhất một bộ đo trên mạng thật (Wi-Fi/LAN).
- [ ] `docs/decisions.md` ghi lại mọi chỗ lệch khỏi tài liệu gốc và lý do.
- [ ] Trích dẫn đã được xác minh (§8, ghi rõ `arXiv:2610.02236v2`).
