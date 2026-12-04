# `croc v11.5.4` — Verified Chunk Dataflow (`docs/dataflow.md`)

> Tài liệu đối chiếu trực tiếp từ mã nguồn thật của `croc v11.5.4` (commit `15a4577e56bf`) trước khi chỉnh sửa, theo yêu cầu §0.6 và Phase 0 trong `agent.md`.

---

## 1. Hằng số và Đơn vị Chunk
- `models.TCP_BUFFER_SIZE = 65536` (`src/models/constants.go:16`)
- **Kích thước chunk dữ liệu:** `chunkSize = models.TCP_BUFFER_SIZE / 2 = 32768` bytes (**32 KiB**), dùng thống nhất tại:
  - `src/croc/chunk_queue.go:77` (`startSenderChunkQueue`)
  - `src/croc/croc.go:3168, 3238` (`recipientInitializeFile`, `recipientGetFileReady`)
  - `src/croc/croc.go:3789` (`sendData`)
- **Giới hạn giải nén chunk gốc:** `maxDecompressedChunkSize = models.TCP_BUFFER_SIZE/2 + 8 = 32776` bytes (`src/croc/croc.go:78`), gồm 8 byte offset + tối đa 32 KiB dữ liệu.

---

## 2. Cơ chế Bắt tay & Thương lượng Tính năng (Handshake)
1. **Kết nối điều khiển & dữ liệu:** `c.connection(0)` là kênh điều khiển (`message.Send` / `message.Decode` — mã hóa bằng `c.Key`, nén Huffman, JSON). Các kết nối `connections[1:]` (mặc định 4 luồng dữ liệu) chạy song song cho chunk payload (`src/croc/chunk_queue.go:93-102`).
2. **Sender gửi `SenderInfo`** (`src/croc/croc.go:3100-3113`, qua `sendSenderInfo` hỗ trợ cả legacy `TypeFileInfo` và `chunked-fileinfo-v1` trong `src/croc/file_manifest.go:34-95`):
   - Đã có sẵn trường `Features []string \`json:",omitempty"\`` (hiện gửi `per-file-compression-v1`).
   - Sender gốc lấy mẫu 256 KiB đầu mỗi file (`shouldCompressFile`, `croc.go:1365-1385`), nén thử Huffman (`compress.CompressTo`), đặt `FileInfo.IsCompressed = len(out)*100 < n*98`.
3. **Receiver xử lý `SenderInfo`** (`processSenderInfo`, `croc.go:2454-2635`):
   - Giải mã bằng `encoding/json.Unmarshal` (không bật `DisallowUnknownFields`, bỏ qua trường lạ và chuỗi lạ trong `Features`).
   - Kiểm tra `supportsFeature(senderInfo.Features, ...)`.
4. **Receiver phản hồi `TypeRecipientReady` với `RemoteFileRequest`** (`croc.go:3227-3251`):
   - Chứa `CurrentFileChunkRanges` (cho Resume), `FilesToTransferCurrentNum`, và `Features []string`.
   - Sender nhận `TypeRecipientReady` (`croc.go:3002-3045`) → bắt đầu `startSenderChunkQueue` → khởi chạy `go c.sendData(...)` cho từng kết nối dữ liệu.

**Kết luận tương thích ngược (§3.1):**
- Thêm feature string `"adaptive-compression-v2"` (và `"adaptive-compression-v1"` cho ablation v1) vào `SenderInfo.Features`, kèm kiểm tra echo trong `RemoteFileRequest.Features` + trường tùy chọn `ReceiverNumCPU`, `ReceiverConns` (`json:",omitempty"`).
- `croc` gốc ở cả hai chiều (sender v2 ↔ receiver gốc và sender gốc ↔ receiver v2) tự động không echo feature → fallback 100% về đường đi gốc.

---

## 3. Đường đi thật của Chunk (Kiểm chứng giả định §2.1, §2.3, §2.4)

### 3.1. Phía gửi (`src/croc/croc.go:3781-3860` — `sendData`)
**Xác nhận quan trọng:**
- **KHÔNG có hàng đợi `send queue` riêng giữa `encode` và `TCP`.** Mỗi kết nối dữ liệu chạy **một goroutine tuần tự** `go c.sendData(workerID, dataConn, file, queue, attempt)`:
  1. `readingPos, ok := queue.claim()` — lấy offset tiếp theo từ `requestedChunkQueue` (`chunk_queue.go:44-53`, bảo vệ bởi `q.mu`).
  2. `n, errRead := fread.ReadAt(payload[8:], readingPos)` — đọc tối đa 32 KiB vào `payload[8:]`.
  3. (Tùy chọn) `c.limiter` (`--throttleUpload`, giới hạn theo byte *trước khi nén*).
  4. Ghi 8 byte `uint64(readingPos)` (little-endian) vào `payload[:8]`, tạo `plain := payload[:8+n]`.
  5. **Nén rồi mới mã hóa** (đã xác nhận 100%):
     - Nếu `c.currentFileUsesCompression()`: `compressedBuffer = compress.CompressTo(compressedBuffer, plain)` (flate `HuffmanOnly`, dùng `sync.Pool` trong `src/compress/compress.go:23-68`).
     - `dataToSend, err = crypt.EncryptAEADTo(encryptedBuffer, ..., c.dataAEAD)` — **AES-256-GCM** (`src/crypt/crypt.go:46-78`, sinh nonce ngẫu nhiên 12 byte + 16 byte auth tag).
  6. `dataConn.Send(dataToSend)` → `comm.Write` (`src/comm/comm.go:200-225`): khóa `c.writeMu`, gắn header 8 byte `["croc"][uint32 len]`, gọi `net.Buffers.WriteTo(c.connection)`.
  7. `c.addProgress(int64(n))`, cập nhật `c.TotalSent`, gọi `queue.complete()`.

### 3.2. Phía nhận (`src/croc/croc.go:3604-3762` — `receiveData`)
Mỗi kết nối dữ liệu chạy một goroutine tuần tự `receiveData`:
1. `data, err := dataConn.ReceiveInto(receiveBuffer)` — đọc header 8 byte + body tái sử dụng buffer (`comm.go:242-298`).
2. Bỏ qua gói ping (`[]byte{1}`).
3. `data, err = crypt.DecryptAEADInPlace(data, c.dataAEAD)` — giải mã AES-GCM tại chỗ (`crypt.go:102-110`).
4. Nếu `c.currentFileUsesCompression()`: `compress.DecompressTo(decompressedBuffer, data, maxDecompressedChunkSize)`.
5. Đọc `position := binary.LittleEndian.Uint64(data[:8])`, kiểm tra biên `chunkFits(fileSize, position, len(data)-8)`.
6. `receiveFile.WriteAt(data[8:], positionInt64)` — ghi song song không giữ `receiveMutex`.
7. Cập nhật `TotalSent`, `TotalChunksTransferred`; khi đủ `CurrentFileChunkCount` → đóng file và gửi `TypeCloseSender`.

---

## 4. Điểm móc tích hợp `Croc-Adapt v2` (Thiết kế sạch & bảo toàn Resume)
- **Định dạng plaintext trong AEAD khi adaptive bật:**
  `[8B position (LE)][1B CodecID]([1B TransformID][1B Param] nếu CodecID & 0x80 != 0)[encoded payload]`
  - **Lợi ích lớn phát hiện từ mã thật:** Đặt `8B position` ngay đầu plaintext *ngoài* lớp nén/biến đổi (nhưng vẫn **nằm trong AEAD** nên được mã hóa và xác thực toàn vẹn). Nhờ vậy:
    1. Bên nhận đọc được ngay `position` (file offset) **trước khi** giải nén và nghịch đảo `columnar(p)` (cần `offset % p`).
    2. `FileProbe`, `ChunkGate`, và các phép biến đổi `stride2`/`columnar`/`bf16` làm việc trên đúng dữ liệu file `payload[8:8+n]` mà không bị 8 byte offset làm nhiễu entropy hay lệch alignment!
    3. Độ dài plaintext trước nén khớp đúng kích thước chunk file (`n <= 32768`), Resume theo `CurrentFileChunkRanges` giữ nguyên 100%.
- **Xác nhận cho T2 (`netest.go`) và T3 (`costmodel.go`):**
  - Vì mỗi kết nối chạy tuần tự `read → process → encrypt → Send`, `link_limited` dùng nhánh **`write_block_ratio`** (tỉ lệ thời gian bị chặn trong `dataConn.Send` trung bình theo các kết nối đang hoạt động).
  - `W_enc = min(số kết nối đang gửi, runtime.NumCPU())` (mặc định tối đa 4 kết nối).
  - Bắt buộc đo `v_crypt_enc` / `v_crypt_dec` của `crypt.EncryptAEADTo` / `crypt.DecryptAEADInPlace` (AES-256-GCM) trong Phase 1.
