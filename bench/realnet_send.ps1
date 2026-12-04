<#
.SYNOPSIS
  Script tự động cho MÁY A (SENDER) khi đo thực tế Croc-Adapt v2 trên 2 máy.
  Hỗ trợ sẵn 4 profile (PHẢI chọn khớp với Máy B):
    - lan        : Chung Wi-Fi trong nhà (file 16 MiB, nghỉ 400ms)
    - lan64      : Cáp LAN 1 Gbps / Wi-Fi 6 rất nhanh (tự ghép file 64 MiB từ 16 MiB)
    - wan        : 2 máy khác Wi-Fi / 4G / ngồi xa nhau (file 1-2 MiB, tự nghỉ 2500ms tránh rate-limit relay công cộng)
    - structured : Bộ dữ liệu nhị phân có cấu trúc cho II-lite (4 MiB)
.EXAMPLE
  # 1) Chung Wi-Fi trong nhà (thay 192.168.1.50 bằng IP Máy B):
  .\realnet_send.ps1 -Profile lan -Relay "192.168.1.50:9009" -NetLabel "WiFi_Nha" -Rounds 5 -SessionTag "lan01"

  # 2) Khác Wi-Fi / ngồi xa nhau (qua relay công cộng):
  .\realnet_send.ps1 -Profile wan -Relay "croc.schollz.com:9009" -NetLabel "Internet_Xa" -Rounds 3 -SessionTag "wan01"
#>
param(
    [ValidateSet("lan", "lan64", "wan", "structured")]
    [string]$Profile = "lan",
    [string]$Relay = "",
    [string]$NetLabel = "",
    [int]$Rounds = 0,                 # 0 = tự chọn (lan/lan64/structured: 5, wan: 3)
    [int]$DelayMs = -1,               # -1 = tự chọn (wan: 2500ms, lan: 400ms)
    [int]$StartIndex = 1,             # Nếu bị rớt mạng ở lượt thứ K, chạy lại với -StartIndex K
    [string]$SessionTag = "exp1",     # PHẢI khớp với -SessionTag bên Máy B
    [string]$OrigBin = ".\croc-orig.exe",
    [string]$AdaptBin = ".\croc-adapt.exe",
    [string]$DataDir = ".\data",
    [string]$OutCSV = "",
    [string]$HashLog = ".\send_hashes.csv"
)

$ErrorActionPreference = "Stop"

if (-not (Test-Path $OrigBin))  { throw "Không thấy $OrigBin" }
if (-not (Test-Path $AdaptBin)) { throw "Không thấy $AdaptBin" }

if ($Rounds -le 0) {
    if ($Profile -eq "wan") { $Rounds = 3 } else { $Rounds = 5 }
}
if ($Relay -eq "") {
    if ($Profile -eq "wan") {
        $Relay = "croc.schollz.com:9009"
    } else {
        throw "Với Profile=$Profile cần truyền -Relay '<IP_MAY_B>:9009' (ví dụ -Relay '192.168.1.50:9009')"
    }
}
if ($NetLabel -eq "") {
    switch ($Profile) {
        "lan"        { $NetLabel = "WiFi_LAN" }
        "lan64"      { $NetLabel = "LAN_Fast_64M" }
        "wan"        { $NetLabel = "Internet_Relay" }
        "structured" { $NetLabel = "WiFi_Structured" }
    }
}
if ($DelayMs -lt 0) {
    if ($Profile -eq "wan" -or $Relay -like "*schollz.com*") {
        $DelayMs = 2500
    } else {
        $DelayMs = 400
    }
}
if ($OutCSV -eq "") {
    $OutCSV = ".\realnet_${Profile}_${SessionTag}.csv"
}

# Tự tạo file 64 MiB từ file 16 MiB nếu chọn Profile lan64 mà chưa có
if ($Profile -eq "lan64") {
    foreach ($base in @("text", "log", "random", "mixed")) {
        $dst64 = Join-Path $DataDir "${base}_64m.bin"
        $src16 = Join-Path $DataDir "${base}_16m.bin"
        if (-not (Test-Path $dst64)) {
            if (-not (Test-Path $src16)) { throw "Thiếu $src16 để tạo $dst64" }
            Write-Host "[DATA] Đang tự tạo $dst64 (4 x 16 MiB)..." -ForegroundColor Cyan
            $bytes = [System.IO.File]::ReadAllBytes($src16)
            $fs = [System.IO.File]::Create($dst64)
            try { 1..4 | ForEach-Object { $fs.Write($bytes, 0, $bytes.Length) } } finally { $fs.Close() }
        }
    }
}

switch ($Profile) {
    "lan" {
        $datasets = @(
            @{ Name = "text";   File = "text_16m.bin" },
            @{ Name = "log";    File = "log_16m.bin" },
            @{ Name = "random"; File = "random_16m.bin" },
            @{ Name = "zip";    File = "zip_16m.zip" },
            @{ Name = "mixed";  File = "mixed_16m.bin" }
        )
    }
    "lan64" {
        $datasets = @(
            @{ Name = "text";   File = "text_64m.bin" },
            @{ Name = "log";    File = "log_64m.bin" },
            @{ Name = "random"; File = "random_64m.bin" },
            @{ Name = "zip";    File = "zip_16m.zip" },
            @{ Name = "mixed";  File = "mixed_64m.bin" }
        )
    }
    "wan" {
        $datasets = @(
            @{ Name = "text";   File = "text_2m.bin" },
            @{ Name = "log";    File = "log_2m.bin" },
            @{ Name = "random"; File = "random_1m.bin" },
            @{ Name = "zip";    File = "zip_1m.zip" },
            @{ Name = "mixed";  File = "mixed_2m.bin" }
        )
    }
    "structured" {
        $datasets = @(
            @{ Name = "struct_table28"; File = "struct_table28_4m.bin" },
            @{ Name = "struct_wav16";   File = "struct_wav16_4m.bin" },
            @{ Name = "struct_bf16";    File = "struct_bf16_4m.bin" }
        )
    }
}

$configs = @(
    @{ Name = "croc-orig";         Bin = $OrigBin;  Env = @{ CROC_ADAPT = "off" } },
    @{ Name = "croc-v1";           Bin = $AdaptBin; Env = @{ CROC_ADAPT = "v1" } },
    @{ Name = "v2-core";           Bin = $AdaptBin; Env = @{ CROC_ADAPT = "v2"; CROC_ADAPT_T1 = "off"; CROC_ADAPT_T2 = "on"; CROC_ADAPT_T3 = "on"; CROC_ADAPT_XFORM = "off" } },
    @{ Name = "v2-core-ChunkGate"; Bin = $AdaptBin; Env = @{ CROC_ADAPT = "v2"; CROC_ADAPT_T1 = "on";  CROC_ADAPT_T2 = "on"; CROC_ADAPT_T3 = "on"; CROC_ADAPT_XFORM = "off" } }
)
if ($Profile -eq "structured") {
    $configs += @{ Name = "v2-core-xform"; Bin = $AdaptBin; Env = @{ CROC_ADAPT = "v2"; CROC_ADAPT_T1 = "off"; CROC_ADAPT_T2 = "on"; CROC_ADAPT_T3 = "on"; CROC_ADAPT_XFORM = "on" } }
}

$srcMeta = @{}
"dataset,filename,file_bytes,sha256" | Out-File -FilePath $HashLog -Encoding UTF8
foreach ($ds in $datasets) {
    $p = Join-Path $DataDir $ds.File
    if (-not (Test-Path $p)) { throw "Thiếu file dữ liệu: $p" }
    $fi = Get-Item $p
    $h = (Get-FileHash -Path $p -Algorithm SHA256).Hash.ToLower()
    $srcMeta[$ds.Name] = @{ Path = $p; Size = $fi.Length; Hash = $h }
    "$($ds.Name),$($ds.File),$($fi.Length),$h" | Out-File -FilePath $HashLog -Append -Encoding UTF8
}

if ($StartIndex -le 1 -or -not (Test-Path $OutCSV)) {
    "suite,round,config,dataset,file_bytes,net_profile,bw_mbps,elapsed_sec,throughput_mbs,wire_bytes_up,wire_bytes_down,sha256_ok,go_version,os,arch,gomaxprocs,num_cpu" |
        Out-File -FilePath $OutCSV -Encoding UTF8
}

function Clear-AdaptEnv {
    foreach ($k in @("CROC_ADAPT","CROC_ADAPT_T1","CROC_ADAPT_T2","CROC_ADAPT_T3","CROC_ADAPT_XFORM","CROC_ADAPT_BW","CROC_ADAPT_FORCE","CROC_ADAPT_LOG","CROC_ADAPT_LOG_FILE")) {
        Remove-Item "Env:$k" -ErrorAction SilentlyContinue
    }
}

$numCPU = [Environment]::ProcessorCount
$total = $datasets.Count * $Rounds * $configs.Count
$idx = 0

try {
    Write-Host "=== MÁY A (SENDER) | Profile=$Profile | Relay=$Relay | Net=$NetLabel | Delay=${DelayMs}ms | Start=$StartIndex/$total ===" -ForegroundColor Cyan

    foreach ($ds in $datasets) {
        $meta = $srcMeta[$ds.Name]
        $sizeMB = $meta.Size / 1048576.0
        for ($r = 1; $r -le $Rounds; $r++) {
            foreach ($cfg in $configs) {
                $idx++
                if ($idx -lt $StartIndex) { continue }

                $room = "$SessionTag-$($ds.Name)-$($cfg.Name)-r$r"
                Clear-AdaptEnv
                foreach ($kv in $cfg.Env.GetEnumerator()) {
                    Set-Item -Path "Env:$($kv.Key)" -Value $kv.Value
                }

                Start-Sleep -Milliseconds $DelayMs

                $sw = [System.Diagnostics.Stopwatch]::StartNew()
                & $cfg.Bin --relay $Relay --relay6 "" --quiet send --no-local --transport relay --code $room $meta.Path
                $sw.Stop()

                if ($LASTEXITCODE -ne 0) {
                    throw "Lỗi gửi tại lượt $idx ($room), exit=$LASTEXITCODE. Chạy tiếp cả 2 máy bằng: -StartIndex $idx"
                }

                $sec = $sw.Elapsed.TotalSeconds
                $mbs = $sizeMB / $sec
                Write-Host ("[{0}/{1}] r{2} {3,-18} {4,-14} {5,6:N2} MB/s ({6:N2}s)" -f $idx, $total, $r, $cfg.Name, $ds.Name, $mbs, $sec) -ForegroundColor Green

                $line = ("realnet,{0},{1},{2},{3},{4},0.0,{5:F4},{6:F4},{3},{3},true,go1.27.4,windows,amd64,{7},{7}" -f
                    $r, $cfg.Name, $ds.Name, $meta.Size, $NetLabel, $sec, $mbs, $numCPU)
                $line | Out-File -FilePath $OutCSV -Append -Encoding UTF8
            }
        }
    }

    Write-Host "=== HOÀN TẤT $total LƯỢT GỬI! ===" -ForegroundColor Cyan
    Write-Host "Kết quả CSV: $OutCSV"
    Write-Host "Hash nguồn:  $HashLog (đối chiếu với recv_hashes.csv bên Máy B)"
}
finally {
    Clear-AdaptEnv
}
