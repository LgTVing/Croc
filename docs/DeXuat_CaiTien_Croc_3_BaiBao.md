# Đề xuất Cải tiến Cơ chế Nén Thích ứng cho `croc` Dựa trên 3 Bài báo Khoa học (2024–2026)

> **Tài liệu kỹ thuật cho nhóm Đồ án Cuối kì — Môn Lập trình Mạng**  
> **Đối tượng cải tiến:** Công cụ truyền file mã nguồn mở `croc` (nền tảng đo hiện tại: `croc v11.5.4`)  
> **Cơ sở tham chiếu nội bộ:** `Chat.txt`, `bao-cao-benchmark.docx`, `dolev2016.pdf`

---

## 0. Bối cảnh Bài toán và Hiện trạng trên `croc`

### 0.1. Hạn chế của `croc` gốc
`croc` gốc sử dụng duy nhất thuật toán nén **Huffman** và thực hiện lấy mẫu nén thử **một lần cho toàn bộ file** (nếu không hiệu quả thì truyền thô `raw`). Cách làm này có 3 hạn chế lớn:
1. **Tỉ lệ nén yếu trên dữ liệu có cấu trúc/văn bản:** Huffman chỉ đạt tỉ lệ nén khoảng `0,60–0,64`, kém xa các codec hiện đại như `s2` hay `zstd` (`0,16–0,34`).
2. **Không thích ứng theo sự thay đổi cục bộ của file:** Nếu file là dạng hỗn hợp (ví dụ file tar/archive chứa lẫn văn bản, log, ảnh, dữ liệu ngẫu nhiên), quyết định một lần ở đầu file sẽ sai cho phần còn lại.
3. **Không nhận biết điều kiện mạng:** `croc` gốc không điều chỉnh độ mạnh của thuật toán nén khi băng thông thay đổi từ mạng rất chậm (1 Mbps) đến LAN/Wi-Fi tốc độ cao (500 Mbps).

### 0.2. Hiện trạng bản thử nghiệm `adaptive` của nhóm (từ `bao-cao-benchmark.docx`)
Bản sửa đổi hiện tại của nhóm chia file thành các chunk **32 KiB**, gắn 1 byte đánh dấu codec ở đầu chunk và sau mỗi chunk gửi xong sẽ ước lượng thời gian trên mỗi byte cho 4 phương án (`raw`, `Huffman`, `s2`, `zstd`) để chọn cho chunk kế tiếp (cơ chế sliding window bước nhảy = 1).

| Nhóm dữ liệu | Kết quả hiện tại (`adaptive / gốc`) | Nhận xét & Điểm nghẽn còn tồn tại |
| :--- | :---: | :--- |
| **File dễ nén** (văn bản, log) | **1,36× – 3,76×** | Rất tốt; byte trên dây giảm còn `26% – 75%`. |
| **File không nén được** (random, zip) | **0,98× – 1,05×** | An toàn; nhận diện được để gửi thẳng, không chậm hơn bản gốc. |
| **File hỗn hợp** (nửa text, nửa random) | **0,92×** (1 Mbps) / **1,05–1,21×** (10–50 Mbps) | **Điểm yếu #1:** Bị trễ phản ứng khi dữ liệu chuyển vùng entropy (từ text sang random) và chọn sai codec ở mạng chậm. |
| **File nhỏ ở mạng chậm** (1 Mbps) | **0,92×** | **Điểm yếu #2:** Ước lượng băng thông dựa vào thời gian lệnh gửi TCP bị đánh lừa vì dữ liệu nhỏ nằm gọn trong *TCP send buffer*. |
| **Chunk 32 KiB độc lập** | — | **Điểm yếu #3:** Chunk nhỏ nén độc lập khó đạt tỉ lệ nén tối ưu nếu không có thêm mức `zstd` hoặc cơ chế tối ưu phù hợp. |

### 0.3. Ba bài báo khoa học mục tiêu
Để giải quyết triệt để các điểm yếu trên và nâng tầm cơ sở khoa học cho đồ án, tài liệu này phân tích và thiết kế triển khai theo 3 bài báo gần 2026 nhất:

1. **Bài báo 1 (ký hiệu ② — GPX):** Zeyu Jia (10/2026), *"An Adaptive Heterogeneous Architecture for High-Ratio, High-Throughput Lossless Compression"*, [arXiv:2610.02236v2](https://arxiv.org/abs/2610.02236v2) ([PDF v2](https://arxiv.org/pdf/2610.02236v2)) *(lưu ý: từ bản `v3`–`v5` tác giả đổi hướng và đổi tiêu đề cùng mã `arXiv:2610.02236` sang GPU lossless compression; nội dung GPX & Zstd nằm đúng ở bản `v1` ngày 28/09/2026 và `v2` ngày 06/10/2026)*.
2. **Bài báo 2 (ký hiệu ④ — OTA Adaptive):** Daniel R. Hughes, Mei Lin, Javier Ortiz, Hannah K. Fischer (1/2026), *"OTA Update Network Delay Modeling and Adaptive Compression Transmission Optimization"*, Preprints.org ([202601.1292/v1](https://www.preprints.org/manuscript/202601.1292/v1)).
3. **Bài báo 3 (ký hiệu ⑤ — CompressStreamDB):** Yu Zhang, Feng Zhang, Hourun Li, Shuhao Zhang, Xiaoguang Guo, Yuxing Chen, Anqun Pan, Xiaoyong Du (9/2024), *"Data-Aware Adaptive Compression for Stream Processing"*, *IEEE Transactions on Knowledge and Data Engineering (TKDE)*, Vol. 36, No. 9, pp. 4531–4549 ([DOI: 10.1109/TKDE.2024.3377710](https://doi.org/10.1109/TKDE.2024.3377710)).

*(Kết hợp bổ trợ lý thuyết entropy/relative entropy theo block từ bài `dolev2016.pdf` mà nhóm đã có sẵn.)*

---

## PHẦN I: PHÂN TÍCH HƯỚNG GIẢI QUYẾT CỦA 3 BÀI BÁO

### 1. Bài báo ② — GPX (arXiv:2610.02236, 10/2026)

#### 1.1. Bài toán và động lực
Các thuật toán nén không mất dữ liệu hiện nay bị phân cực rõ rệt:
- Các codec công nghiệp tốc độ cao (như `LZ4`, `Zstd` mức thấp) ưu tiên thông lượng lớn nhưng nhanh chóng chạm trần tỉ lệ nén trên dữ liệu có cấu trúc phức tạp.
- Các bộ nén mật độ siêu cao (như `PAQ/ZPAQ` dạng context-mixing) lại quá chậm và khó song song hóa.

GPX giải quyết khoảng trống này bằng kiến trúc **thích ứng đa tầng (adaptive heterogeneous architecture)** vừa đạt tỉ lệ nén cao, vừa giữ được thông lượng giải nén cỡ GB/s.

#### 1.2. Cơ chế kỹ thuật cốt lõi
1. **Autonomous Structural Decision Probe (Bộ thăm dò cấu trúc tự động siêu nhẹ):**
   - Trước khi nén mỗi khối dữ liệu, GPX chạy một bộ thăm dò mất khoảng **31,6 µs** (chi phí overhead **< 0,05%**).
   - Bộ thăm dò đánh giá nhanh đặc tính thống kê, cấu trúc lặp và ranh giới entropy (**adaptive entropy boundaries**) để quyết định dữ liệu có đáng biến đổi/nén sâu hay không.
2. **Reversible Domain Transforms (Biến đổi miền khả nghịch):**
   - Áp dụng các phép tiền xử lý khả nghịch (như chuyển vị stride cho dữ liệu cảm biến, chuyển vị cột cho bảng, chuẩn hóa mã máy) nhằm làm lộ các mẫu lặp trước khi đưa vào bộ mã hóa entropy.
3. **Multi-Hypothesis Sequence Optimization & MDL Gating:**
   - Dùng tìm kiếm chùm (beam search tăng tốc bằng AVX2) kết hợp tiêu chí độ dài mô tả tối thiểu (*Minimum Description Length — MDL*) ngay trên đường bay để chọn chuỗi match/literal tốt nhất.
4. **Hai chế độ tương thích với Zstandard:**
   - **Track A (Tương thích chuẩn RFC 8878):** Chèn trực tiếp chuỗi match/literal đã tối ưu vào khung chuẩn của `libzstd` (`ZSTD_compressSequences`) → tạo ra luồng `.zst` hợp lệ mà **mọi bộ giải nén Zstd tiêu chuẩn đều đọc được**.
   - **Track B / A+B:** Bọc thêm lớp biến đổi miền trước khi nén để đạt tỉ lệ nén vượt trội hơn cả Zstd mức 9–14 mà vẫn duy trì thông lượng cạnh tranh.

#### 1.3. Giá trị rút ra cho `croc`
- **Nên học:** Tư tưởng **probe siêu nhẹ (< 0,05% overhead)** trước khi nén từng chunk và giữ **tương thích chuẩn Zstd (RFC 8878)** ở phía giải nén.
- **Không nên bê nguyên:** Phần tăng tốc GPU/AVX2 beam search và biến đổi miền phức tạp (vì `croc` viết bằng thuần Go, chạy đa nền tảng và truyền file tổng quát).

---

### 2. Bài báo ④ — OTA Update Network Delay Modeling & Adaptive Compression (Preprints.org, 1/2026)

#### 2.1. Bài toán và động lực
Trên các đường truyền có băng thông hạn chế và biến thiên mạnh (như IoT, mạng vệ tinh, 4G/Wi-Fi yếu ở dải **0,5–10 Mbps**), dùng cấu hình nén tĩnh dẫn đến:
- Khi mạng suy giảm đột ngột: gói tin lớn gây nghẽn hàng đợi, tăng độ trễ và tỉ lệ mất gói.
- Khi mạng thoáng hơn: nén quá nặng lại làm tăng độ trễ xử lý ở đầu gửi.

#### 2.2. Cơ chế kỹ thuật cốt lõi
1. **Bayesian Short-Term Network Delay Prediction (Dự đoán độ trễ mạng ngắn hạn bằng Bayesian):**
   - Thay vì tin tuyệt đối vào một phép đo tức thời (vốn rất nhiễu do jitter và bộ đệm), hệ thống duy trì phân phối hậu nghiệm cập nhật liên tục cho độ trễ/băng thông mạng ngắn hạn.
   - Dự đoán được xu hướng nghẽn/giảm băng thông trước khi quyết định mức độ nén cho khối dữ liệu tiếp theo.
2. **Adaptive Compression Aggressiveness (Điều chỉnh độ mạnh nén động):**
   - Tự động chuyển đổi độ mạnh nén (trong bài gốc là chiến lược kết hợp **Brotli–LZMA**) theo trạng thái kênh truyền dự đoán.
   - Ràng buộc cứng về hiệu quả đầu-cuối: chỉ tăng cường độ nén khi đảm bảo tổng thời gian `T_nén + T_truyền` giảm thực sự so với truyền thô.
3. **Dynamic Block Segmentation (Phân đoạn khối động):**
   - Điều chỉnh kích thước khối truyền dựa theo độ ổn định và độ trễ của đường truyền để hạn chế chi phí truyền lại khi mất gói.

#### 2.3. Kết quả thực nghiệm & giá trị rút ra cho `croc`
- **Kết quả bài báo:** Trong dải mạng 0,5–10 Mbps, giảm **41% mất gói** và tăng **29% tốc độ truyền dữ liệu**.
- **Nên học:** Cơ chế **ước lượng & dự đoán trạng thái mạng ngắn hạn chống nhiễu** (Bayesian / EWMA có trọng số) để khắc phục trực tiếp lỗi ước lượng băng thông sai do TCP buffer ở 1 Mbps của nhóm.
- **Không nên bê nguyên:** Không dùng cặp Brotli–LZMA vì quá chậm cho mạng 50–500 Mbps; không thay đổi kích thước chunk quá tự do nếu làm hỏng cơ chế resume theo chunk của `croc`.

---

### 3. Bài báo ⑤ — CompressStreamDB (IEEE TKDE, 2024)

#### 3.1. Bài toán và động lực
Trong xử lý luồng dữ liệu tốc độ cao, băng thông mạng có thể chiếm tới **70%** thời gian thực thi, nhưng nếu áp dụng nén nặng truyền thống (như Gzip) thì bản thân việc nén/giải nén lại ngốn tới **90,5%** tổng thời gian chạy (thời gian giải nén có thể lâu gấp **2,09× – 31,37×** thời gian xử lý chính).

#### 3.2. Cơ chế kỹ thuật cốt lõi
1. **Kho thuật toán nén nhẹ đa dạng theo đặc tính dữ liệu:**
   - Tích hợp 9 phương pháp nén nhẹ khác nhau thay vì dùng một thuật toán duy nhất cho mọi kiểu dữ liệu.
2. **Data-Aware Cost Model (Mô hình chi phí nhận biết dữ liệu):**
   - Định lượng rõ sự đánh đổi giữa **chi phí CPU nén/giải nén** và **lợi ích giảm dung lượng truyền/lưu trữ** theo đặc trưng dữ liệu đo được trực tuyến.
   - Bộ điều khiển chọn phương án có **tổng chi phí thấp nhất** thay vì chọn phương án có tỉ lệ nén cao nhất.
3. **Xử lý trực tiếp trên dữ liệu nén:**
   - Với hệ CSDL luồng, CompressStreamDB cho phép chạy toán tử SQL mà không giải nén.

#### 3.3. Kết quả thực nghiệm & giá trị rút ra cho `croc`
- **Kết quả bài báo:** Tăng thông lượng trung bình **3,24× – 3,84×**, giảm độ trễ trung bình **68,0%**, tiết kiệm **68,7%** dung lượng lưu trữ/truyền.
- **Nên học:** Tư tưởng **Data-Aware Cost Model** — mô hình hóa toán học bài toán chọn codec bằng tổng chi phí end-to-end dựa trên đặc trưng dữ liệu và tốc độ CPU thực tế. Đây cũng là trích dẫn **IEEE Q1 (TKDE)** cực kỳ uy tín cho báo cáo.
- **Không nên bê nguyên:** Các codec chuyên biệt theo cột SQL (RLE/Delta theo cột) và cơ chế không giải nén (vì `croc` phải khôi phục file nhị phân chính xác từng bit).

---

### 4. Bảng so sánh tổng hợp 3 bài báo

| Tiêu chí | Bài ② — GPX (10/2026) | Bài ④ — OTA Adaptive (1/2026) | Bài ⑤ — CompressStreamDB (2024) |
| :--- | :--- | :--- | :--- |
| **Nguồn / Độ uy tín** | arXiv:2610.02236 (mới nhất) | Preprints.org (2026) | IEEE TKDE (Tạp chí Q1 uy tín cao) |
| **Trọng tâm tối ưu** | Nén sâu + tốc độ cao nhờ probe cấu trúc & tương thích Zstd | Ổn định & tăng tốc trên mạng yếu/biến động | Cân bằng CPU nén vs lợi ích băng thông bằng Cost Model |
| **Tín hiệu đầu vào chính** | Cấu trúc & ranh giới entropy của dữ liệu | Dự đoán độ trễ/băng thông mạng ngắn hạn (Bayesian) | Đặc trưng dữ liệu + chi phí CPU & truyền |
| **Điểm mạnh nhất khi áp dụng cho `croc`** | Phát hiện tức thì chunk khó nén/chuyển vùng ở **file hỗn hợp** | Sửa lỗi ước lượng tốc độ mạng ở **1 Mbps & file nhỏ** | Cung cấp **hàm mục tiêu toán học** thống nhất cho bộ chọn codec |
| **Rủi ro nếu bê nguyên vào `croc`** | Quá nặng (AVX2/GPU beam search) | Brotli–LZMA làm nghẽn CPU ở 500 Mbps; đổi chunk phá vỡ resume | Thiết kế cho bảng SQL & không giải nén |

---

## PHẦN II: HƯỚNG TRIỂN KHAI ĐỘC LẬP DỰ KIẾN CHO TỪNG BÀI BÁO TRÊN `croc`

Để nhóm có thể thử nghiệm tách biệt (ablation) và kiểm chứng đóng góp thực sự của từng hướng trên mã nguồn Go của `croc`, dưới đây là thiết kế triển khai độc lập cho cả 3 bài.

---

### Hướng độc lập A — Triển khai theo Bài ② (GPX-Inspired: Lightweight Structural/Entropy Probe + Multi-Level Zstd)

#### A.1. Mục tiêu
Loại bỏ độ trễ phản ứng 1 chunk của bộ điều khiển hiện tại bằng cách **đánh giá khả năng nén của chính chunk hiện tại ngay trước khi nén**, với chi phí dưới vài chục microsecond.

#### A.2. Kiến trúc triển khai trong `croc`
- **Bước 1 — Module `FastChunkProbe` (chạy thuần Go trên từng chunk 32 KiB):**
  - Lấy mẫu nhanh `M = 2048` byte phân bố đều (ví dụ 4 lát cắt 512 byte tại đầu, 1/3, 2/3 và cuối chunk 32 KiB) để tránh bị đánh lừa nếu chỉ đầu chunk là header text còn thân chunk là dữ liệu ngẫu nhiên.
  - Tính 3 chỉ số siêu nhẹ trong một lượt quét `O(M)`:
    1. **Shannon Entropy ước lượng** $H \in [0, 8]$ (bit/byte) qua bảng tần suất 256 phần tử (`[256]uint16`).
    2. **Số byte phân biệt (Unique Byte Count)** $U \in [1, 256]$: dữ liệu nén rồi (zip/jpg/random) gần như luôn có $U > 240$ trên mẫu 2 KiB.
    3. **Tỉ lệ lặp cục bộ nhanh (Fast Match Ratio)** $L \in [0, 1]$: băm nhanh các cửa sổ 4-byte vào bảng băm cố định 1024 ô (`[1024]uint32`) để đếm tỉ lệ trùng lặp kiểu LZ77.
    4. *(Tùy chọn bổ trợ từ `dolev2016.pdf`):* Tính **Relative Entropy (KL Divergence)** $D_{\text{KL}}(P_{\text{curr}} \| P_{\text{prev}})$ so với phân phối chunk trước để phát hiện điểm chuyển vùng dữ liệu (*regime switch*).
- **Bước 2 — Quy tắc định tuyến tức thì (Zero-Lag Decision Gate):**
  - **Cửa thoát nhanh (Incompressible Bypass):** Nếu $H > 7{,}85$ và $L < 0{,}03$ → lập tức chọn **`raw`** (không thử nén, không tốn CPU).
  - **Vùng dễ nén cao ($H < 5{,}5$ hoặc $L > 0{,}35$):** Ưu tiên **`zstd`** (tùy chọn mức nhanh `SpeedFastest` hoặc `SpeedDefault`) hoặc `s2` khi mạng rất nhanh.
  - **Vùng trung gian ($5{,}5 \le H \le 7{,}85$):** Dùng kết quả probe để chọn giữa `s2` và `zstd-fastest`, hoặc chạy thử nén định kỳ để hiệu chỉnh ngưỡng.
- **Bước 3 — Tận dụng `zstd` chuẩn RFC 8878 + tùy chọn Dictionary:**
  - Dùng thư viện `github.com/klauspost/compress/zstd` (chuẩn RFC 8878, cực nhanh trên Go, tái sử dụng encoder theo pool để tránh cấp phát rác GC).
  - Tùy chọn nâng cao: với các chunk 32 KiB liên tiếp cùng loại (khi $D_{\text{KL}}$ nhỏ), thử dùng **preset dictionary** hoặc **rolling previous-chunk history** (nếu chế độ truyền tuần tự cho phép) để cải thiện tỉ lệ nén trên chunk nhỏ.

#### A.3. Mã giả cấu trúc Go dự kiến
```go
type ProbeFeatures struct {
    Entropy     float64 // H in [0, 8]
    UniqueBytes int     // U in [1, 256]
    MatchRatio  float64 // L in [0, 1] (4-byte rolling hash hit rate)
    RelEntropy  float64 // KL divergence vs previous chunk
}

func ProbeChunk(chunk []byte, prevHist *[256]float64) ProbeFeatures {
    // 1. Lấy mẫu 4 đoạn x 512B rải đều trên 32KiB (tổng 2KiB)
    // 2. Đếm tần suất byte -> tính H, UniqueBytes, RelEntropy
    // 3. Quét 4-byte hash vào bảng [1024]uint32 trên stack (0 heap alloc) -> MatchRatio
    // Chi phí mục tiêu: ~5 - 15 microseconds trên CPU hiện đại (<0.1% của 32KiB @ 500Mbps)
}
```

#### A.4. Kịch bản kiểm chứng độc lập
- Test trọng tâm: **File hỗn hợp nhiều đoạn chuyển đổi** (Text 25% → Random 25% → Log 25% → Zip 25%).
- Kỳ vọng: Xóa bỏ hoàn toàn hiện tượng nén nhầm khi chuyển từ Text sang Random; giữ overhead probe < 1% ở 500 Mbps.

---

### Hướng độc lập B — Triển khai theo Bài ④ (Network-Aware Bayesian/EWMA Delay & Backpressure Controller)

#### B.1. Mục tiêu
Khắc phục triệt để **sai số ước lượng băng thông do TCP send buffer** ở mạng chậm (1 Mbps) và tự động điều chỉnh cường độ nén theo trạng thái đường truyền biến thiên thực tế (Wi-Fi/WAN chập chờn).

#### B.2. Phân tích nguyên nhân lỗi ước lượng mạng hiện tại
Trong bản benchmark cũ, bên gửi đo `duration = time.Since(t0)` quanh lời gọi `conn.Write(buf)`.
- Với TCP, hệ điều hành có **kernel send buffer** (thường 64 KiB – vài MiB).
- Khi file nhỏ hoặc ở đầu phiên 1 Mbps, nhiều chunk 32 KiB đầu tiên được chép vào kernel buffer trong vài chục microsecond → bộ điều khiển tưởng mạng đang chạy hàng trăm Mbps → chọn **`raw` hoặc nén nhẹ** thay vì **`zstd` nén mạnh** → kết quả ở 1 Mbps bị chậm hơn bản gốc (`0,92×`).

#### B.3. Kiến trúc triển khai trong `croc`
- **Bước 1 — Đo băng thông thực tế chống nhiễu TCP buffer (chọn 1 hoặc kết hợp 2 cơ chế):**
  1. **Application-level Progress ACK (độc lập hệ điều hành, chạy tốt qua relay):** Mỗi `K` chunk (ví dụ mỗi 4 chunk hoặc mỗi 100 ms), bên nhận phản hồi nhẹ một bản tin ACK chứa `(bytes_received_on_wire, recv_timestamp)` trên kênh điều khiển sẵn có của `croc`. Bên gửi tính **delivery rate thực tế**:
     $$B_{\text{obs}} = \frac{\Delta \text{bytes}_{\text{wire}}}{\Delta t_{\text{ack}}}$$
  2. **Sender-side Backpressure & Queue Depth (học từ `zstd --adapt`):** Tạo một bounded channel (ví dụ sức chứa `N = 8` chunk) giữa worker nén và goroutine ghi socket.
     - Nếu độ đầy hàng đợi `queueFill > 70%`: mạng đang chậm hơn CPU nén → tăng áp lực nén (chuyển lên `zstd` level cao hơn).
     - Nếu `queueFill < 20%`: mạng đang rút nhanh hơn CPU → hạ cường độ nén (`s2` hoặc `raw`) để tránh bỏ đói đường truyền.
- **Bước 2 — Bộ lọc Bayesian / EWMA dự đoán băng thông ngắn hạn:**
  - Khởi tạo phân phối tiên nghiệm thận trọng (prior bảo thủ, ví dụ giả định ban đầu ở mức trung bình ~20 Mbps thay vì vô cực, tránh chọn sai cho vài chunk đầu).
  - Cập nhật hậu nghiệm Gaussian-Gaussian (hoặc Kalman 1D đơn giản, chính là dạng giải tích nhẹ của Bayesian update):
    $$\hat{B}_t = \hat{B}_{t-1} + K_t (B_{\text{obs}, t} - \hat{B}_{t-1}), \quad K_t = \frac{P_{t-1} + Q}{P_{t-1} + Q + R}$$
    trong đó $Q$ là phương sai biến động băng thông mạng, $R$ là phương sai nhiễu đo. Khi mạng thay đổi đột ngột (ví dụ người dùng đi xa router Wi-Fi), độ lệch lớn kích hoạt tăng $Q$ tạm thời để hội tụ nhanh.
- **Bước 3 — Thang mức nén thích ứng theo băng thông (thay Brotli–LZMA của bài gốc bằng thang Go thực dụng):**
  - Mạng rất chậm ($\hat{B}_t < 5$ Mbps): ưu tiên `zstd-better` (level ~6) nếu dữ liệu nén được.
  - Mạng trung bình ($5 \le \hat{B}_t < 40$ Mbps): `zstd-default` (level ~3) hoặc `zstd-fastest` (level ~1).
  - Mạng nhanh ($40 \le \hat{B}_t < 200$ Mbps): `s2` hoặc `zstd-fastest`.
  - Mạng rất nhanh ($\hat{B}_t \ge 200$ Mbps): `s2` hoặc `raw` tùy độ nén và tải CPU.
- **Bước 4 — Đánh giá phân đoạn chunk (tùy chọn thí nghiệm):**
  - Thử nghiệm cố định 32 KiB so với 64 KiB / 128 KiB theo mức băng thông ở đầu phiên (session-level chunk sizing) thay vì đổi giữa chừng để giữ nguyên độ đơn giản của cơ chế resume trong `croc`.

#### B.4. Kịch bản kiểm chứng độc lập
- Test trọng tâm: **File nhỏ (256 KiB – 4 MiB) ở 1 Mbps**, **mạng biến thiên động** (đổi giới hạn proxy theo kịch bản `50 Mbps → 1 Mbps → 50 Mbps` ngay trong lúc truyền), và **Wi-Fi thật có jitter/mất gói**.
- Kỳ vọng: Xóa lỗi `0,92×` ở ô 1 Mbps; tốc độ hội tụ < 0,5 giây khi băng thông thay đổi đột ngột.

---

### Hướng độc lập C — Triển khai theo Bài ⑤ (Data-Aware Cost Model & Online Learning / Bandit Selector)

#### C.1. Mục tiêu
Thay quy tắc chọn cứng bằng một **mô hình chi phí toán học (Data-Aware Cost Model)** kết hợp **học trực tuyến (Contextual Bandit)** và đo lường chặt chẽ độ tối ưu thông qua chỉ số **Regret so với Oracle** (đúng định hướng mục 4 của `bao-cao-benchmark.docx`).

#### C.2. Kiến trúc triển khai trong `croc`
- **Bước 1 — Mô hình hóa tổng thời gian truyền đầu-cuối (End-to-End Cost Model):**
  Với mỗi chunk kích thước $S$ và mỗi codec ứng viên $c \in \mathcal{C} = \{\text{raw}, \text{s2}, \text{zstd-1}, \text{zstd-3}, \text{zstd-6}\}$:
  $$\hat{T}(c \mid \mathbf{x}, B_{\text{net}}) = \underbrace{\frac{S}{\hat{v}_{\text{enc}}(c, \mathbf{x})}}_{\text{Thời gian nén}} + \underbrace{\frac{S \cdot \hat{r}(c, \mathbf{x}) + h_{\text{hdr}}}{B_{\text{net}}}}_{\text{Thời gian truyền qua dây}} + \underbrace{\alpha_{\text{pipe}} \cdot \frac{S}{\hat{v}_{\text{dec}}(c, \mathbf{x})}}_{\text{Chi phí giải nén}}$$
  Trong đó:
  - $\mathbf{x}$: vector đặc trưng dữ liệu (ví dụ phân nhóm entropy thành 4–5 bucket: rất thấp / thấp / trung bình / cao).
  - $\hat{v}_{\text{enc}}, \hat{v}_{\text{dec}}$: tốc độ nén và giải nén ước lượng theo máy (được hiệu chỉnh online bằng EMA).
  - $\hat{r}(c, \mathbf{x})$: tỉ lệ kích thước sau nén dự đoán (`compressed_size / original_size`).
  - $h_{\text{hdr}}$: overhead header chunk (vài byte).
  - $\alpha_{\text{pipe}} \in [0, 1]$: hệ số đường ống (vì bên nhận giải nén song song khi bên gửi đang truyền chunk kế tiếp, nên trong pipeline thời gian giải nén thường được che khuất một phần, trừ khi CPU bên nhận là nút thắt).

- **Bước 2 — Cơ chế học trực tuyến kiểu Contextual Bandit (giảm chi phí thăm dò):**
  - Vấn đề của bản cũ: nếu chỉ dựa vào số đo của chunk trước cho codec đang chạy, bộ điều khiển **không biết tỉ lệ nén thực tế của các codec khác** trên loại dữ liệu mới trừ khi thử lại.
  - Giải pháp **Bucketed UCB / Discounted Thompson Sampling (hoặc $\epsilon$-greedy có điều kiện)**:
    - Chia không gian đặc trưng dữ liệu thành $K$ ngữ cảnh (context buckets theo entropy $H$).
    - Trong mỗi bucket, duy trì ước lượng $(\hat{r}_c, \hat{v}_{\text{enc}, c})$ cho từng codec $c$.
    - Phần lớn các chunk (ví dụ 95%) chọn **khai thác (exploit)**: $c^* = \arg\min_c \hat{T}(c)$.
    - Chỉ khi bước vào bucket mới hoặc với xác suất nhỏ $\epsilon$ (ví dụ 2–5%, hoặc khi phát hiện độ lệch dự đoán vượt ngưỡng), hệ thống mới **thăm dò (explore)** một codec ứng viên khác để cập nhật bảng thống kê.
    - Nhờ vậy, chi phí thăm dò gần như bằng 0 nhưng vẫn thích nghi khi chuyển sang file/đoạn dữ liệu lạ.

- **Bước 3 — Công cụ đo `Oracle` và `Regret` (điểm ăn điểm lớn cho báo cáo khoa học):**
  - Xây dựng chế độ đo offline/benchmark `--eval-oracle`: với mỗi chunk, chạy thử tất cả $c \in \mathcal{C}$ ngoài luồng đo chính để tìm chi phí tối ưu lý thuyết $T_{\text{oracle}}(i) = \min_{c \in \mathcal{C}} T_{\text{true}}(i, c)$.
  - Định nghĩa **Normalized Regret**:
    $$\text{Regret} = \frac{\sum_{i=1}^{N} \big(T_{\text{chosen}}(i) - T_{\text{oracle}}(i)\big)}{\sum_{i=1}^{N} T_{\text{oracle}}(i)} \times 100\%$$
  - Chỉ số này chứng minh một cách định lượng bộ điều khiển của nhóm tiến sát giới hạn tối ưu lý thuyết đến mức nào (ví dụ Regret < 3–5%).

---

## PHẦN III: HƯỚNG TRIỂN KHAI TỔNG QUÁT GỘP CẢ 3 BÀI BÁO CHO `croc`

### 1. Tổng hợp mâu thuẫn & Ma trận dung hòa thiết kế

Nếu ghép nguyên bản 3 bài báo sẽ nảy sinh 5 xung đột. Bảng dưới đây chốt cách dung hòa để kiến trúc tổng hợp **không mâu thuẫn, gọn nhẹ trong Go và giữ nguyên các tính năng cốt lõi của `croc`**:

| # | Xung đột khi ghép nguyên bản | Quyết định dung hòa trong kiến trúc tổng quát |
| :-: | :--- | :--- |
| 1 | Bài ⑤ dùng nén cột/không giải nén; Bài ② dùng biến đổi miền nặng & GPU/AVX2 vs `croc` truyền file nhị phân thuần Go | Chỉ lấy **lightweight probe** của ② và **Cost Model** của ⑤; chạy trên tập codec thực dụng thuần Go tương thích chuẩn: `{raw, s2, zstd-1, zstd-3, zstd-6}`. |
| 2 | Bài ④ đổi kích thước chunk động vs Bài ② cần khối lớn vs `croc` resume theo chunk 32 KiB | **Giữ kích thước chunk cố định trong phiên** (mặc định 32 KiB, tùy chọn thương lượng 64/128 KiB lúc bắt tay cho file lớn) để bảo toàn hoàn toàn cơ chế resume và đa luồng của `croc`. |
| 3 | Bài ④ dùng Brotli–LZMA quá nặng ở 500 Mbps vs Bài ⑤ dùng nén nhẹ chưa đủ sâu ở 1 Mbps | Dùng thang 5 mức phủ trọn dải 1–500+ Mbps: `raw` (bypass) → `s2` (siêu nhanh) → `zstd-1` → `zstd-3` → `zstd-6` (nén mạnh thay cho Brotli/LZMA). |
| 4 | Chạy 3 lớp trên mỗi chunk 32 KiB ở 500 Mbps (~2.000 chunk/s) dễ gây overhead & lock contention giữa các goroutine | Tách rõ **Fast Path (lock-free, ~10 µs/chunk)** và **Slow Path (cập nhật mạng/thống kê theo chu kỳ 50–100 ms qua atomic snapshot)**. |
| 5 | Nguy cơ mất tương thích ngược với `croc` chuẩn | Thêm **capability negotiation** ở bước handshake: gặp `croc` gốc tự động fallback về Huffman/raw chuẩn; cả hai cùng hỗ trợ mới bật `adaptive-v2`. |

---

### 2. Kiến trúc tổng thể: Unified 3-Tier Adaptive Compression Pipeline (`Croc-Adapt v2`)

```mermaid
flowchart TD
    IN["Chunk 32 KiB từ File Reader"] --> T1["Tầng 1: Fast Data Probe (Bài ② + Dolev 2016)\nMẫu 2 KiB -> H, UniqueBytes, MatchRatio, DeltaH"]
    T1 --> GATE{"Fast Bypass Gate\nH > 7.85 & Match < 0.03 ?"}
    GATE -- "Có (Không nén được)" --> RAW["Chọn ngay: RAW (0 CPU nén)"]
    GATE -- "Không (Có thể nén)" --> T3["Tầng 3: Data-Aware Cost Model & Bandit (Bài ⑤)\nTính T_hat(c) cho c in {raw, s2, zstd-1, zstd-3, zstd-6}"]

    NET["TCP Socket / Receiver ACK / Queue Depth"] --> T2["Tầng 2: Bayesian Network Predictor (Bài ④ + zstd --adapt)\nƯớc lượng B_net & Backpressure (Cập nhật mỗi 50-100 ms)"]
    T2 -- "Atomic Snapshot (B_net, QueuePressure)" --> T3

    T3 --> ENC["Encode Chunk + Gắn 1-byte Codec Header"]
    RAW --> ENC
    ENC --> Q["Bounded Send Queue -> Multi-TCP Senders"]
    ENC -. "Cập nhật online (r_actual, v_enc)\ntheo Entropy Bucket" .-> T3
```

#### Chi tiết chức năng từng tầng (không chồng chéo):

1. **Tầng 1 — Data Characterization & Fast Bypass (Từ Bài ② + `dolev2016.pdf`):**
   - **Đầu vào:** `chunk []byte` (32 KiB).
   - **Xử lý:** Lấy 4 lát cắt 512 B (tổng 2 KiB), tính trong 1 vòng lặp không cấp phát heap:
     - Shannon entropy $H$, số byte phân biệt $U$, tỉ lệ lặp 4-byte $L$, và chỉ báo chuyển vùng $\Delta H = |H - H_{\text{prev}}|$ (hoặc KL divergence rút gọn).
   - **Đầu ra:**
     - Nếu không nén được → kích hoạt **Fast Bypass** chọn `raw` ngay lập tức (tốn ~10 µs, không gọi encoder, giải quyết triệt để độ trễ 1 chunk ở file hỗn hợp).
     - Ngược lại → phân chunk vào **1 trong 4 Entropy Bucket**:
       - `B0` ($H < 4{,}0$): siêu lặp (log lặp, zero-heavy, XML/JSON thừa nhiều).
       - `B1` ($4{,}0 \le H < 5{,}8$): văn bản/mã nguồn thông thường.
       - `B2` ($5{,}8 \le H < 7{,}0$): nhị phân nén được một phần (thực thi, DB, dữ liệu cấu trúc).
       - `B3` ($7{,}0 \le H \le 7{,}85$): cận biên (chỉ nén khi mạng rất chậm và $L$ đủ cao).

2. **Tầng 2 — Network Telemetry & Bayesian Prediction (Từ Bài ④ + `zstd --adapt`):**
   - **Tách hoàn toàn khỏi hot-path từng chunk:** Chạy trên một goroutine nền hoặc cập nhật định kỳ mỗi `50–100 ms` rồi ghi ra `atomic.Value` để các worker nén đọc **không cần khóa (lock-free)**.
   - **Nguồn đo chống nhiễu TCP buffer:**
     - Kết hợp **Receiver Wire-Bytes ACK** (bên nhận báo lại số byte thật đã nhận qua mạng định kỳ) để tính tốc độ giao hàng thật $B_{\text{obs}}$;
     - Kết hợp **Queue Backpressure** ($q \in [0, 1]$, tỉ lệ đầy của hàng đợi đầu ra nối vào các kết nối TCP của `croc`).
   - **Bộ lọc Bayesian 1D (Kalman):**
     - Lọc mượt $B_{\text{obs}}$ thành dự báo $\hat{B}_{\text{net}}$ kèm độ bất định $P_t$.
     - **Hiệu chỉnh bằng Backpressure:** Khi hàng đợi gần đầy ($q > 0{,}75$), hệ số điều chỉnh giảm băng thông hiệu dụng $\hat{B}_{\text{eff}} = \hat{B}_{\text{net}} \cdot (1 - \beta (q - 0{,}5))$ để khuyến khích chọn mức nén mạnh hơn; khi hàng đợi trống ($q < 0{,}2$), nới lỏng về nén nhẹ/nhanh để bơm đầy đường truyền.
     - **Cold-Start an toàn cho file nhỏ:** Trước khi nhận được ACK đầu tiên, dùng tốc độ prior bảo thủ (ví dụ `10 Mbps` nếu qua relay công cộng, `100 Mbps` nếu kết nối LAN trực tiếp mà `croc` đã phát hiện được trong giai đoạn local discovery!).

3. **Tầng 3 — Unified Data-Aware Cost Model & Lightweight Bandit (Từ Bài ⑤):**
   - **Không gian hành động (5 mức chuẩn, gọn nhẹ, phủ toàn dải mạng):**

     | Mã byte header | Codec | Đặc tính chính | Dải sử dụng tối ưu |
     | :---: | :--- | :--- | :--- |
     | `0x00` | `raw` | Không nén, 0 CPU | File đã nén/random hoặc mạng cực nhanh |
     | `0x01` | `s2` | Nén siêu nhanh (> 500–1000 MB/s), tỉ lệ vừa | Mạng LAN nhanh 100–500+ Mbps, CPU yếu |
     | `0x02` | `zstd-1` (`SpeedFastest`) | Nhanh + tỉ lệ nén tốt hơn `s2` rõ rệt | Mạng trung bình–nhanh (20–200 Mbps) |
     | `0x03` | `zstd-3` (`SpeedDefault`) | Cân bằng tỉ lệ nén và CPU | Mạng 5–50 Mbps |
     | `0x04` | `zstd-6` (`SpeedBetterCompression`) | Nén sâu (thay thế thực dụng cho Brotli/LZMA) | Mạng rất chậm (0,5–10 Mbps), file text/log |

     *(Lưu ý: Codec `Huffman` của bản gốc có thể giữ mã `0x05` để tương thích hoặc làm mốc so sánh, nhưng trong thực tế `s2` và `zstd-1` đều vượt trội cả về tốc độ lẫn tỉ lệ nén.)*

   - **Quy tắc chọn codec cho chunk $i$ thuộc bucket $b \in \{B0, B1, B2, B3\}$:**
     $$c^* = \arg\min_{c \in \mathcal{C}} \left[ \frac{S}{\hat{v}_{\text{enc}}(b, c)} + \frac{S \cdot \hat{r}(b, c) + 1}{\hat{B}_{\text{eff}}} + \alpha_{\text{pipe}} \cdot \frac{S}{\hat{v}_{\text{dec}}(b, c)} \right]$$
   - **Thăm dò thích ứng (Lightweight Exploration):**
     - Mỗi bucket lưu trạng thái riêng `(r_ema, v_enc_ema, count)`.
     - Lần đầu tiên gặp một bucket (hoặc khi phát hiện $\Delta H$ lớn kéo dài — chuyển vùng dữ liệu mới), thử nhanh 2 ứng viên tiềm năng nhất (ví dụ `s2` và `zstd-3` tùy $\hat{B}_{\text{eff}}$) để neo lại $\hat{r}(b, c)$ thực tế, sau đó khai thác 96–98% thời gian và chỉ thăm dò ngẫu nhiên $\epsilon = 2\%$ khi có thay đổi băng thông lớn.
   - **Cập nhật số liệu:** Sau khi nén xong chunk bằng codec $c^*$, cập nhật ngay `r_actual = len(compressed) / len(raw)` và `v_enc_actual = len(raw) / encode_time` vào bucket $b$ bằng EMA ($\gamma = 0{,}2$).

---

### 3. Thiết kế Giao thức & Tương thích ngược với `croc` chuẩn

1. **Thương lượng năng lực ở Handshake (Capability Negotiation):**
   - Trong gói tin trao đổi metadata ban đầu giữa sender và receiver (giai đoạn sau PAKE), thêm trường tùy chọn `AdaptiveCodecVersion: 2`.
   - Nếu receiver không hiểu/không trả về `AdaptiveCodecVersion >= 2` (tức là `croc` gốc): sender tự động tắt `Croc-Adapt v2` và chạy đúng cơ chế gốc của `croc` → **đảm bảo 100% tương thích ngược**.
2. **Định dạng gói tin chunk (Framing):**
   - Mỗi chunk giữ đúng chỉ số khối (`chunk_index`) và offset gốc của `croc` để **chức năng Resume khi đứt mạng hoạt động y hệt bản gốc**.
   - Payload truyền đi có cấu trúc cực gọn: `[1 byte CodecID] + [Compressed Payload]`. Overhead chỉ là **1 byte / 32.768 byte (~0,003%)**.
3. **Kênh phản hồi ACK băng thông nhẹ:**
   - Receiver gửi 1 gói feedback nhỏ (16 byte: `TotalWireBytes`, `TimestampNs`) mỗi 100 ms hoặc mỗi 16 chunk trên kênh điều khiển → overhead < 160 byte/giây, hoàn toàn không đáng kể ngay cả ở 1 Mbps.
4. **An toàn đa luồng (Concurrency Safety trong Go):**
   - `croc` mở nhiều kết nối TCP song song (mặc định 4 luồng).
   - Mỗi worker nén giữ riêng một `zstd.Encoder` (từ `sync.Pool`) để không tranh chấp bộ nhớ.
   - Tầng 2 ghi `NetState` qua `atomic.Pointer[NetState]`; Tầng 3 đọc snapshot lock-free để tính toán và chỉ cập nhật bảng thống kê bucket bằng mutex cực ngắn (vài chục nanosecond) hoặc sharded theo bucket.

---

### 4. Pseudocode chi tiết cho Pipeline Tổng quát (`Croc-Adapt v2`)

```go
type CodecID uint8

const (
    CodecRaw   CodecID = 0x00
    CodecS2    CodecID = 0x01
    CodecZstd1 CodecID = 0x02 // SpeedFastest
    CodecZstd3 CodecID = 0x03 // SpeedDefault
    CodecZstd6 CodecID = 0x04 // SpeedBetterCompression
)

type NetSnapshot struct {
    EffBandwidthBps float64 // B_eff đã lọc Bayesian + hiệu chỉnh Backpressure
    QueueFillRatio  float64 // 0.0 -> 1.0
    HasRealAck      bool
}

type BucketStats struct {
    RatioEMA  [5]float64 // ước lượng compressed/raw cho 5 codec
    EncBpsEMA [5]float64 // ước lượng tốc độ nén (bytes/s)
    DecBpsEMA [5]float64 // ước lượng tốc độ giải nén (bytes/s)
    Samples   [5]uint32
}

// Hàm xử lý 1 chunk 32KiB tại worker nén
func (ctrl *AdaptiveController) ProcessChunk(raw []byte) (CodecID, []byte) {
    // --- TẦNG 1: Fast Probe (Bài ② + Dolev2016) ---
    feat := ProbeChunkFast(raw) // mẫu 2KiB, ~10us, 0 heap alloc
    if feat.Entropy > 7.85 && feat.MatchRatio < 0.03 {
        return CodecRaw, raw // Fast Bypass cho dữ liệu không nén được
    }
    bucket := classifyEntropyBucket(feat.Entropy) // 0..3

    // --- TẦNG 2: Đọc trạng thái mạng lock-free (Bài ④ + Backpressure) ---
    net := ctrl.netState.Load() // atomic pointer, 0 lock
    bEff := net.EffBandwidthBps

    // --- TẦNG 3: Data-Aware Cost Model + Lightweight Bandit (Bài ⑤) ---
    codec := ctrl.selectCodec(bucket, feat, bEff)

    // Thực thi nén bằng encoder tái sử dụng trong sync.Pool
    t0 := time.Now()
    out := ctrl.encode(codec, raw)
    encDur := time.Since(t0).Seconds()

    // Fallback an toàn: nếu nén xong lại phình to hơn hoặc tiết kiệm quá ít
    if codec != CodecRaw && len(out) >= len(raw)-64 {
        ctrl.updateStats(bucket, codec, float64(len(out))/float64(len(raw)), float64(len(raw))/max(encDur, 1e-6))
        return CodecRaw, raw
    }

    // Cập nhật thống kê online cho bucket hiện tại
    ratio := float64(len(out)) / float64(len(raw))
    encBps := float64(len(raw)) / max(encDur, 1e-6)
    ctrl.updateStats(bucket, codec, ratio, encBps)

    return codec, out
}

func (ctrl *AdaptiveController) selectCodec(b int, feat ProbeFeatures, bEff float64) CodecID {
    stats := ctrl.loadBucketSnapshot(b)
    chunkSize := 32768.0

    // Thăm dò nhẹ (Explore) nếu bucket chưa đủ mẫu cho các ứng viên hợp lý theo dải mạng
    if candidate, ok := ctrl.shouldExplore(stats, bEff); ok {
        return candidate
    }

    // Khai thác (Exploit): tối thiểu hóa thời gian đầu-cuối T_hat(c)
    bestCodec := CodecRaw
    bestTime := chunkSize / bEff // chi phí gửi raw

    for _, c := range []CodecID{CodecS2, CodecZstd1, CodecZstd3, CodecZstd6} {
        tEnc := chunkSize / stats.EncBpsEMA[c]
        tWire := (chunkSize*stats.RatioEMA[c] + 1.0) / bEff
        tDec := ctrl.alphaPipe * (chunkSize / stats.DecBpsEMA[c])
        tTotal := tEnc + tWire + tDec
        if tTotal < bestTime {
            bestTime = tTotal
            bestCodec = c
        }
    }
    return bestCodec
}
```

---

### 5. Kế hoạch Thực nghiệm, Đánh giá & Lộ trình cho Nhóm

#### 5.1. Thiết kế thực nghiệm Ablation Study (Chứng minh đóng góp của từng bài báo)
Chạy so sánh 6 cấu hình trên cùng tập dữ liệu và điều kiện mạng để thấy rõ giá trị tăng thêm của từng tầng:

1. `croc-orig`: `croc v11.5.4` nguyên bản (mốc nền).
2. `croc-v1`: Bản `adaptive` hiện tại của Hiếu (từ `bao-cao-benchmark.docx`).
3. `croc-A` (chỉ Bài ②): Bản v1 + **Tầng 1 Fast Probe & Bypass**.
4. `croc-B` (chỉ Bài ④): Bản v1 + **Tầng 2 Bayesian Bandwidth + Backpressure**.
5. `croc-C` (chỉ Bài ⑤): Bản v1 + **Tầng 3 Data-Aware Cost Model + 5 mức codec**.
6. `croc-full` (**Gộp ② + ④ + ⑤**): Full 3-Tier Pipeline, so sánh trực tiếp với đường giới hạn lý thuyết **`Oracle`** (tính chỉ số **Regret %**).

#### 5.2. Bộ kịch bản benchmark nâng cấp (khắc phục hạn chế báo cáo cũ)
- **Dữ liệu thực tế (thay vì chỉ dữ liệu tổng hợp):**
  - Văn bản/mã nguồn thật (repo mã nguồn, JSON/CSV lớn, Silesia Corpus).
  - Log hệ thống thật.
  - Dữ liệu không nén được (`.zip`, `.mp4`/`.jpg`, `random`).
  - **File hỗn hợp đa phân đoạn:** ghép xen kẽ `Text → Zip → Log → Random → Code` (nhiều lần chuyển vùng liên tiếp) và **file nhỏ (256 KiB, 1 MiB, 4 MiB)** ở 1 Mbps.
- **Điều kiện mạng:**
  - Mạng giả lập tĩnh: `1, 10, 50, 500 Mbps` (giữ nguyên để đối chiếu với báo cáo cũ) + thêm kịch bản **mạng biến thiên động** (`50 → 1 → 50 Mbps`).
  - **Mạng thực tế (bắt buộc cho báo cáo cuối kì):** Đo giữa 2 máy thật qua **Wi-Fi** và **LAN Gigabit** (có jitter và mất gói tự nhiên).
- **Tính chặt chẽ thống kê:**
  - Chạy tối thiểu **10 lượt/ô**, báo cáo **Trung vị (Median) + Khoảng tin cậy 95% (95% CI)** hoặc độ lệch chuẩn, kiểm chứng SHA-256 100% lượt đo, đồng thời đo thêm **CPU utilization (%)** và **Regret (%)**.

#### 5.3. Lộ trình triển khai gợi ý (3 tuần)
- **Tuần 1 — Nền tảng & Tầng 1 + Tầng 2:**
  - Implement `FastChunkProbe` (Tầng 1) + benchmark chi phí microsecond trên 32 KiB.
  - Implement cơ chế đo băng thông thật (Receiver ACK + Queue Backpressure + bộ lọc Bayesian 1D — Tầng 2) và xác minh sửa được lỗi `0,92×` ở 1 Mbps.
- **Tuần 2 — Tầng 3, Tích hợp Full Pipeline & Oracle:**
  - Tích hợp 5 mức codec (`raw`, `s2`, `zstd-1/3/6`) + Data-Aware Cost Model + Bandit theo entropy bucket.
  - Viết chế độ đo `Oracle` & tính `Regret`; kiểm thử tương thích ngược với `croc v11.5.4` gốc và kiểm thử Resume khi ngắt kết nối giữa chừng.
- **Tuần 3 — Benchmark toàn diện & Viết báo cáo:**
  - Chạy đủ Ablation Study trên mạng giả lập (tĩnh + biến thiên) và mạng Wi-Fi/LAN thật.
  - Vẽ biểu đồ thông lượng, byte trên dây, thời gian thích ứng khi chuyển vùng/đổi băng thông, và biểu đồ Regret so với Oracle; hoàn thiện báo cáo & slide bảo vệ.
