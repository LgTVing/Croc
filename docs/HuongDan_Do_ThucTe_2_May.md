# Hướng dẫn Chi tiết Chạy Đo Thực tế `Croc-Adapt v2` trên 2 Máy

> **Mục đích:** Hoàn thiện phần thực nghiệm trên **mạng thật** (Wi-Fi, LAN Gigabit, 4G Hotspot / Relay Internet) có độ trễ (RTT), dao động (jitter) và mất gói thực tế — khép kín yêu cầu cuối cùng của `agent.md` §10 và hạn chế đã nêu trong `bao-cao-benchmark.docx`.

---

## 1. Chuẩn bị Trước khi Đo (Cả 2 Máy)

### 1.1. Copy bộ file cần thiết sang 2 máy
Tạo thư mục `C:\croc_bench` trên **cả Máy A (Sender — máy gửi)** và **Máy B (Receiver — máy nhận)**:

- **Cả 2 máy đều cần chép:**
  1. `CuoiKi\croc-adapt\croc-orig.exe` → `C:\croc_bench\croc-orig.exe`
  2. `CuoiKi\croc-adapt\croc-adapt.exe` → `C:\croc_bench\croc-adapt.exe`
- **Riêng Máy A (Sender) chép thêm:**
  3. `CuoiKi\croc-adapt\bench\realnet_send.ps1` → `C:\croc_bench\realnet_send.ps1`
  4. Thư mục `CuoiKi\croc-adapt\bench\data\` → `C:\croc_bench\data\` (tối thiểu gồm: `text_16m.bin`, `log_16m.bin`, `random_16m.bin`, `zip_16m.zip`, `mixed_16m.bin`; nếu đo thêm ②-lite thì chép thêm `struct_table28_4m.bin`, `struct_wav16_4m.bin`, `struct_bf16_4m.bin`).
- **Riêng Máy B (Receiver) chép thêm:**
  5. `CuoiKi\croc-adapt\bench\realnet_recv.ps1` → `C:\croc_bench\realnet_recv.ps1`

> **Mẹo quan trọng cho mạng Wi-Fi 5/6 hoặc cáp LAN Gigabit (≥ 100 Mbps):**  
> File 16 MiB truyền qua LAN 1 Gbps chỉ mất ~0,3–0,5 giây (thời gian bắt tay PAKE chiếm gần nửa). Nếu đo trên mạng rất nhanh, nên tạo thêm bộ file **64 MiB** trên Máy A để số liệu sạch hơn (chỉ cần ghép 4 lần file 16 MiB bằng lệnh PowerShell):
> ```powershell
> cd C:\croc_bench\data
> foreach ($f in @("text_16m.bin","log_16m.bin","random_16m.bin","mixed_16m.bin")) {
>     $b = [System.IO.File]::ReadAllBytes($f)
>     $fs = [System.IO.File]::Create($f.Replace("_16m", "_64m"))
>     1..4 | ForEach-Object { $fs.Write($b, 0, $b.Length) }
>     $fs.Close()
> }
> ```
> *(Nếu dùng file 64 MiB, đổi `_16m` thành `_64m` trong mảng `$datasetsCore` của cả 2 file `.ps1`.)*

### 1.2. Đảm bảo môi trường đo sạch (Tránh nhiễu số liệu)
- Tắt tạm: OneDrive/Google Drive sync, tải Windows Update, trình duyệt đang xem video/tải file, VPN (nếu đo LAN/Wi-Fi nội bộ).
- Cắm sạc cả 2 laptop và chọn chế độ nguồn **Best Performance** (tránh CPU giảm xung khi chạy pin).
- Cho phép PowerShell chạy script cục bộ (chạy 1 lần trên mỗi máy nếu bị chặn):
  ```powershell
  Set-ExecutionPolicy -Scope CurrentUser -ExecutionPolicy RemoteSigned
  ```

### 1.3. Mở Tường lửa Windows trên Máy B (Chỉ cần làm 1 lần cho Kịch bản Wi-Fi/LAN)
Khi chạy relay cục bộ trên Máy B ở cổng `9009–9013`, Windows Firewall mặc định sẽ chặn kết nối từ Máy A sang. Mở **PowerShell (Run as Administrator)** trên **Máy B** và chạy đúng 1 lệnh:
```powershell
New-NetFirewallRule -DisplayName "CrocBench_Relay" -Direction Inbound -Protocol TCP -LocalPort 9009-9013 -Action Allow -Profile Any
```
*(Sau khi đo xong toàn bộ đồ án, xóa quy tắc tường lửa này bằng lệnh: `Remove-NetFirewallRule -DisplayName "CrocBench_Relay"`.)*

### 1.4. Ghi lại Thông số Môi trường Mạng (Bắt buộc đưa vào Báo cáo)
1. **Trên Máy B**, tìm địa chỉ IPv4 trong mạng LAN/Wi-Fi:
   ```powershell
   ipconfig
   ```
   Tìm dòng `IPv4 Address` của card Wi-Fi hoặc Ethernet (ví dụ: `192.168.1.50`).
2. **Trên Máy A**, kiểm tra kết nối, đo RTT nền, jitter và tốc độ liên kết Wi-Fi:
   ```powershell
   # Đo 30 gói ping để ghi RTT min/avg/max và packet loss
   ping -n 30 192.168.1.50

   # Xem chuẩn Wi-Fi (Wi-Fi 5/6, băng tần 2.4/5 GHz, tốc độ link, cường độ tín hiệu %)
   netsh wlan show interfaces

   # Ghi thông tin CPU máy gửi (làm tương tự trên Máy B)
   wmic cpu get Name,NumberOfCores,NumberOfLogicalProcessors
   ```
   Ghi lại toàn bộ kết quả trên vào bảng thông số thí nghiệm (kèm khoảng cách 2 máy tới router).

---

## 2. Kịch bản 1 (Khuyến nghị nhất): Đo Tự động 2 Máy qua Wi-Fi hoặc Cáp LAN

### Vì sao nên chạy `croc relay` trên Máy B thay vì dùng local discovery mặc định?
Nhiều router Wi-Fi ở trường/KTX/quán cà phê **chặn gói UDP multicast**, khiến local discovery của `croc` âm thầm thất bại và tự đẩy dữ liệu vòng sang máy chủ công cộng ở Mỹ (`croc.schollz.com`) mà người đo không hề hay biết!  
Khi bật `-StartLocalRelay` trên Máy B:
- Máy B chạy relay cục bộ ở cổng `9009–9013` (với `--join-limit-window 1s` để không bao giờ bị giới hạn tốc độ mở phòng khi chạy 100 lượt liên tiếp).
- Máy A gửi thẳng tới `<IP_MAY_B>:9009..9013` → **100% dữ liệu đi trực tiếp qua sóng Wi-Fi hoặc cáp LAN giữa 2 máy**, không qua Internet, ổn định tuyệt đối.

### Bước chạy tự động (Chỉ 1 lệnh mỗi máy!)

Script đã hỗ trợ sẵn 4 `-Profile` thực tế:
- `lan`: Chung Wi-Fi trong nhà (file **16 MiB**, 5 vòng, tự bật relay cục bộ trên Máy B, nghỉ 400 ms).
- `lan64`: Cáp LAN 1 Gbps / Wi-Fi 6 rất nhanh (**tự động ghép file 64 MiB** từ 16 MiB trên Máy A, 5 vòng).
- `wan`: 2 máy khác Wi-Fi / 4G / ngồi xa nhau (file **1–2 MiB**, 3 vòng = ~95 MB tổng, tự trỏ `croc.schollz.com:9009` và tự nghỉ **2.500 ms** tránh rate-limit relay công cộng).
- `structured`: Bộ file nhị phân có cấu trúc 4 MiB cho `②-lite` (`table28`, `wav16`, `bf16`).

> **Tính năng nối tiếp khi rớt mạng (`-StartIndex`):** Nếu đang đo tới lượt thứ `K` mà Wi-Fi chập chờn bị ngắt, không cần chạy lại từ đầu — cả 2 máy chỉ cần chạy lại đúng lệnh cũ kèm `-StartIndex K` để đo tiếp và ghi nối vào CSV.

1. **Chạy trên Máy B (Receiver) trước:**
   Mở PowerShell tại `C:\croc_bench` và chạy:
   ```powershell
   cd C:\croc_bench
   # Chung Wi-Fi nhà (16 MiB):
   .\realnet_recv.ps1 -Profile lan -NetLabel "WiFi_Nha" -SessionTag "lan01"

   # Hoặc nếu mạng Wi-Fi 6 / LAN 1 Gbps rất nhanh (64 MiB):
   # .\realnet_recv.ps1 -Profile lan64 -NetLabel "LAN_1Gbps" -SessionTag "lan64"
   ```
   Chờ thấy dòng màu vàng: `=== MÁY B (RECEIVER) SẴN SÀNG ... ===`.

2. **Chạy trên Máy A (Sender) ngay sau đó** *(thay `192.168.1.50` bằng IPv4 thật của Máy B)*:
   ```powershell
   cd C:\croc_bench
   # Chung Wi-Fi nhà (16 MiB):
   .\realnet_send.ps1 -Profile lan -Relay "192.168.1.50:9009" -NetLabel "WiFi_Nha" -SessionTag "lan01"

   # Hoặc 64 MiB (tự ghép file 64 MiB nếu chưa có):
   # .\realnet_send.ps1 -Profile lan64 -Relay "192.168.1.50:9009" -NetLabel "LAN_1Gbps" -SessionTag "lan64"
   ```
   - Kết quả tự lưu ra `realnet_lan_lan01.csv` (máy A) và `recv_hashes.csv` (máy B).
   - Muốn đo thêm bộ cấu trúc (`②-lite`), chạy tiếp `-Profile structured -SessionTag "struct01"` trên cả 2 máy.

3. **Kiểm tra nhanh kết nối trước khi chạy đủ 5 vòng:**
   Nên test thử `-Rounds 1 -SessionTag "test01"` trước. Nếu vòng 1 chạy trơn tru 100% thì mới bỏ `-Rounds 1` để chạy đủ 5 vòng.

---

## 3. Kịch bản 2: Đo qua Mạng có RTT Cao & Mất gói Thật (4G Hotspot / Internet)

Mục đích: chứng minh trên mạng di động có độ trễ thực (40–150 ms) và mất gói tự nhiên, `Croc-Adapt v2` **không bị bóp nghẹt băng thông** (nhờ giữ nguyên TCP send buffer mặc định) và vẫn nén sâu hiệu quả.

### Cách 2A — 2 Máy khác Wi-Fi / Ngồi cách xa nhau / 4G Hotspot (Qua Relay công cộng)
- **KHÔNG cần** mở Firewall Windows, **KHÔNG cần** xem IP LAN.
- Chỉ cần dùng `-Profile wan` (tự chọn file nhỏ `1–2 MiB`, tự chạy 3 vòng = ~95 MB tổng, tự trỏ về `croc.schollz.com:9009` và tự nghỉ **2,5 giây** giữa các lượt để không bị relay công cộng chặn giới hạn tốc độ mở phòng):
  - **Máy B:**
    ```powershell
    .\realnet_recv.ps1 -Profile wan -NetLabel "Internet_Xa" -SessionTag "wan01"
    ```
  - **Máy A:**
    ```powershell
    .\realnet_send.ps1 -Profile wan -NetLabel "Internet_Xa" -SessionTag "wan01"
    ```
  *(Toàn bộ 60 lượt đo chỉ mất khoảng 3–5 phút và dưới 100 MB dung lượng mạng.)*

### Cách 2B — Mô phỏng RTT 50–100 ms & Mất gói 1% ở Mức Gói thật trên Windows bằng Clumsy
Nếu muốn kiểm chứng độc lập tác động của **RTT thật 80 ms + packet loss 1%** trên chính 2 máy trong mạng LAN:
1. Tải **Clumsy 0.3** (công cụ mã nguồn mở dùng driver WinDivert ở tầng gói Windows).
2. Chạy Clumsy (Run as Admin) trên Máy A với bộ lọc: `tcp.DstPort >= 9009 and tcp.DstPort <= 9013 or tcp.SrcPort >= 9009 and tcp.SrcPort <= 9013`.
3. Tích chọn **Lag = 40 ms** (Inbound + Outbound ⇒ RTT thật = 80 ms) và **Drop = 1%**, bấm **Start**, rồi chạy y hệt Kịch bản 1 với `-NetLabel "LAN_RTT80ms_Loss1pct"`.

---

## 4. Kịch bản 3: Đo Thủ công Từng Lệnh (Dùng để Demo trực tiếp trước Giảng viên)

Nếu cần demo nhanh tại lớp (so sánh trực tiếp `croc-orig` vs `v2-core-ChunkGate` trên file `mixed_16m.bin` hoặc `struct_table28_4m.bin`):

### Demo 1 — Chạy `croc` gốc
- **Máy B** (nếu đã mở `croc-orig.exe relay` ở 1 cửa sổ riêng):
  ```powershell
  $env:CROC_SECRET = "demo-orig-01"
  .\croc-orig.exe --relay 127.0.0.1:9009 --relay6 "" --yes --overwrite --out .\recv_tmp
  ```
- **Máy A:**
  ```powershell
  $sw = [System.Diagnostics.Stopwatch]::StartNew()
  .\croc-orig.exe --relay 192.168.1.50:9009 --relay6 "" send --no-local --transport relay --code demo-orig-01 .\data\mixed_16m.bin
  $sw.Stop()
  "croc-orig: {0:N2} s | {1:N2} MB/s" -f $sw.Elapsed.TotalSeconds, (16.0 / $sw.Elapsed.TotalSeconds)
  ```

### Demo 2 — Chạy `Croc-Adapt v2` (`core + ChunkGate`)
- **Máy B:**
  ```powershell
  $env:CROC_ADAPT = "v2"; $env:CROC_ADAPT_T1 = "on"; $env:CROC_ADAPT_T2 = "on"; $env:CROC_ADAPT_T3 = "on"; $env:CROC_ADAPT_XFORM = "off"
  $env:CROC_SECRET = "demo-v2-01"
  .\croc-adapt.exe --relay 127.0.0.1:9009 --relay6 "" --yes --overwrite --out .\recv_tmp
  ```
- **Máy A** *(bật thêm `CROC_ADAPT_LOG=1` để xuất log từng chunk ra CSV cho thầy xem biểu đồ chọn codec trực tiếp!)*:
  ```powershell
  $env:CROC_ADAPT = "v2"; $env:CROC_ADAPT_T1 = "on"; $env:CROC_ADAPT_T2 = "on"; $env:CROC_ADAPT_T3 = "on"; $env:CROC_ADAPT_XFORM = "off"
  $env:CROC_ADAPT_LOG = "1"; $env:CROC_ADAPT_LOG_FILE = ".\demo_chunks.csv"
  $sw = [System.Diagnostics.Stopwatch]::StartNew()
  .\croc-adapt.exe --relay 192.168.1.50:9009 --relay6 "" send --no-local --transport relay --code demo-v2-01 .\data\mixed_16m.bin
  $sw.Stop()
  "croc-adapt v2: {0:N2} s | {1:N2} MB/s" -f $sw.Elapsed.TotalSeconds, (16.0 / $sw.Elapsed.TotalSeconds)
  ```
- **Demo thêm `②-lite` trên bảng nhị phân `struct_table28_4m.bin`:** Chỉ cần đổi `$env:CROC_ADAPT_XFORM = "on"` ở cả 2 máy và gửi `.\data\struct_table28_4m.bin`.

---

## 5. Kịch bản 4: Đo 1 Máy tính Windows + 1 Điện thoại Android (Termux)

Rất hữu ích nếu chỉ có 1 laptop và 1 điện thoại Android (chứng minh thiết bị không đồng nhất x86_64 ↔ ARM64):

1. **Biên dịch chéo ngay trên máy Windows** (tại `d:\Lập trình mạng\CuoiKi\croc-adapt`):
   ```powershell
   $env:PATH = "C:\Users\Admin\go-sdk\go\bin;$env:PATH"
   $env:CGO_ENABLED = "0"; $env:GOOS = "linux"; $env:GOARCH = "arm64"
   go build -o croc-adapt-android .
   ```
   *(Làm tương tự trên commit gốc để có `croc-orig-android`, hoặc tắt bằng `CROC_ADAPT=off` vì `croc-adapt` khi `CROC_ADAPT=off` chạy đúng 100% đường code gốc.)*
2. **Trên điện thoại Android:**
   - Cài **Termux** (từ F-Droid hoặc GitHub releases).
   - Chép `croc-adapt-android` vào điện thoại (qua cáp USB hoặc gửi qua `croc` gốc!), mở Termux và chép vào thư mục home (vì `/sdcard` không cho cấp quyền chạy):
     ```bash
     termux-setup-storage
     cp /sdcard/Download/croc-adapt-android ~/croc-adapt
     chmod +x ~/croc-adapt
     mkdir -p ~/recv
     ```
3. **Chạy relay trên Laptop Windows** (`.\croc-orig.exe relay --ports 9009,9010,9011,9012,9013 --join-limit-window 1s`), mở firewall port `9009–9013` trên Laptop, rồi:
   - **Trên điện thoại (Termux):**
     ```bash
     CROC_ADAPT=v2 CROC_ADAPT_T1=on CROC_ADAPT_T2=on CROC_ADAPT_T3=on CROC_SECRET=phone-01 \
       ~/croc-adapt --relay <IP_LAPTOP>:9009 --relay6 "" --yes --overwrite --out ~/recv
     ```
   - **Trên Laptop:** Gửi file qua `--relay 127.0.0.1:9009 --no-local --transport relay --code phone-01`.

---

## 6. Kịch bản 5: Kiểm thử Tương thích ngược & Resume Thực tế Giữa 2 Máy

Chụp màn hình 2 bài kiểm thử này đưa vào phụ lục báo cáo để chứng minh độ tin cậy thực chiến:

1. **Tương thích ngược 2 chiều:**
   - Lượt 1: Máy A chạy `croc-adapt.exe` (`CROC_ADAPT=v2`), Máy B chạy **`croc-orig.exe`** → truyền xong, khớp SHA-256.
   - Lượt 2: Máy A chạy **`croc-orig.exe`**, Máy B chạy `croc-adapt.exe` (`CROC_ADAPT=v2`) → truyền xong, khớp SHA-256.
2. **Resume khi đứt mạng thật:**
   - Máy A gửi `mixed_16m.bin` (hoặc `struct_table28_4m.bin` với `XFORM=on`) ở tốc độ chậm (4G hoặc Wi-Fi xa router).
   - Khi thanh tiến trình trên Máy B chạy tới khoảng **40–60%**, nhấn **`Ctrl+C`** trên Máy B (hoặc tắt Wi-Fi 5 giây rồi bật lại).
   - Chạy lại lệnh gửi & nhận (trên Máy B **bỏ `--overwrite`** để `croc` hiện thông báo `Resume 'mixed_16m.bin'? (y/N)` → bấm `y`).
   - Kiểm tra `Get-FileHash -Algorithm SHA256` trên cả 2 máy khớp 100%.

---

## 7. Đối chiếu SHA-256 100% & Vẽ Biểu đồ Báo cáo Sau khi Đo xong

### 7.1. Kiểm tra tự động 100% lượt nhận khớp SHA-256
Chép file `recv_hashes.csv` từ Máy B về thư mục `C:\croc_bench` trên Máy A và chạy lệnh kiểm tra chéo:
```powershell
$send = Import-Csv .\send_hashes.csv
$recv = Import-Csv .\recv_hashes.csv
$map = @{}
foreach ($s in $send) { $map[$s.dataset] = $s.sha256 }

$bad = 0
foreach ($r in $recv) {
    if ($map[$r.dataset] -ne $r.sha256) {
        Write-Host "MISMATCH: r$($r.round) $($r.config) $($r.dataset)" -ForegroundColor Red
        $bad++
    }
}
Write-Host ("Kiểm tra xong {0} lượt nhận: {1} lỗi SHA-256" -f $recv.Count, $bad) -ForegroundColor Green
```

### 7.2. Tính Median, Bootstrap 95% CI và Vẽ Biểu đồ
Chép `realnet_results.csv` về `d:\Lập trình mạng\CuoiKi\croc-adapt\bench\results\` rồi chạy trực tiếp script phân tích sẵn có:
```powershell
cd "d:\Lập trình mạng\CuoiKi\croc-adapt"
python bench/analyze.py --mode ablation --csv bench/results/realnet_results.csv --out bench/results/charts_realnet
```
*(Lưu ý: nếu muốn vẽ thêm biểu đồ cho nhãn mạng tùy chỉnh như `WiFi_5GHz` trong `analyze.py`, chỉ cần dùng bảng kết quả in ra terminal đã có sẵn **Median MB/s + Speedup [95% CI]** cho từng ô để đưa thẳng vào mục bổ sung của `BaoCao_KetQua_Croc_Adapt_v2.docx`!)*

### 7.3. Đo thêm lượng Byte thật truyền qua card mạng (Tùy chọn với Wireshark)
Nếu muốn ghi chính xác cả cột **Byte trên dây** trên mạng thật (vì `realnet_send.ps1` không đi qua proxy đếm byte):
- Mở **Wireshark** trên Máy A, chọn card **Wi-Fi / Ethernet**, đặt filter:
  `tcp.port >= 9010 and tcp.port <= 9013`
- Sau mỗi lượt chạy, vào **Statistics → Capture File Properties** (hoặc **Conversations → TCP**) đọc tổng số **Bytes** truyền đi giữa Máy A và Máy B.

---

## 8. Xử lý Lỗi Thường gặp

| Triệu chứng | Nguyên nhân | Cách khắc phục |
|---|---|---|
| Máy A báo `could not connect` / timeout tới `<IP_MAY_B>:9009` | Windows Firewall trên Máy B chặn, hoặc Wi-Fi bật **AP Isolation** (thường gặp ở Wi-Fi công cộng/trường học) | Chạy lệnh mở Firewall ở Mục 1.3; nếu `ping <IP_MAY_B>` không thông do AP Isolation, chuyển sang **phát Hotspot từ 1 điện thoại** cho 2 laptop cùng bắt |
| Tốc độ chậm bất thường (~2–5 MB/s) dù đang ngồi cạnh router Wi-Fi | Quên cờ `--no-local` hoặc không trỏ đúng `--relay <IP_MAY_B>:9009`, khiến `croc` đẩy vòng ra relay công cộng ở Mỹ | Luôn kiểm tra Máy A có `--relay <IP_MAY_B>:9009 --no-local --transport relay` và Máy B đang mở `croc-orig.exe relay` |
| Chạy được ~15 lượt thì báo lỗi kết nối | Bật `croc relay` mà quên `--join-limit-window 1s` (mặc định giới hạn 30 lần/phút/IP) | Dùng script `realnet_recv.ps1 -StartLocalRelay` (đã bật sẵn `--join-limit-window 1s`) |
| Script lệch pha (Máy A xong lượt trước, Máy B kẹt chờ) | Lỗi mạng giữa chừng ở 1 lượt hoặc truyền sai `-Suite` / `-SessionTag` giữa 2 máy | Kiểm tra `-Suite`, `-Rounds`, `-SessionTag` giống hệt nhau trên cả 2 máy; nếu đứt giữa chừng, đổi `-SessionTag "wifi02"` rồi chạy lại |
| Không chạy được file `.ps1` (`running scripts is disabled`) | Chính sách bảo mật mặc định của PowerShell | Chạy `Set-ExecutionPolicy -Scope CurrentUser RemoteSigned` rồi chạy lại |
