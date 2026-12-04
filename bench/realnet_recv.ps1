<#
.SYNOPSIS
  Script tự động cho MÁY B (RECEIVER) khi đo thực tế Croc-Adapt v2 trên 2 máy.
  Hỗ trợ sẵn 4 profile:
    - lan        : Chung Wi-Fi trong nhà (file 16 MiB, relay cục bộ trên Máy B)
    - lan64      : Cáp LAN 1 Gbps / Wi-Fi 6 rất nhanh (file 64 MiB)
    - wan        : 2 máy khác Wi-Fi / 4G / ngồi xa nhau (file 1-2 MiB, qua relay công cộng)
    - structured : Bộ dữ liệu nhị phân có cấu trúc cho II-lite (4 MiB)
.EXAMPLE
  # 1) Chung Wi-Fi trong nhà:
  .\realnet_recv.ps1 -Profile lan -StartLocalRelay -NetLabel "WiFi_Nha" -Rounds 5 -SessionTag "lan01"

  # 2) Khác Wi-Fi / ngồi xa nhau (qua relay công cộng, KHÔNG cần mở firewall):
  .\realnet_recv.ps1 -Profile wan -Relay "croc.schollz.com:9009" -NetLabel "Internet_Xa" -Rounds 3 -SessionTag "wan01"
#>
param(
    [ValidateSet("lan", "lan64", "wan", "structured")]
    [string]$Profile = "lan",
    [string]$Relay = "",
    [switch]$StartLocalRelay,
    [string]$NetLabel = "",
    [int]$Rounds = 0,                 # 0 = tự chọn (lan/lan64/structured: 5, wan: 3)
    [int]$StartIndex = 1,             # Nếu bị rớt mạng ở lượt thứ K, chạy lại với -StartIndex K
    [string]$SessionTag = "exp1",     # PHẢI khớp với -SessionTag bên Máy A
    [string]$OrigBin = ".\croc-orig.exe",
    [string]$AdaptBin = ".\croc-adapt.exe",
    [string]$OutDir = ".\recv_tmp",
    [string]$HashLog = ".\recv_hashes.csv"
)

$ErrorActionPreference = "Stop"

if (-not (Test-Path $OrigBin))  { throw "Không thấy $OrigBin" }
if (-not (Test-Path $AdaptBin)) { throw "Không thấy $AdaptBin" }
New-Item -ItemType Directory -Force -Path $OutDir | Out-Null

# Tự chọn mặc định thông minh theo Profile
if ($Rounds -le 0) {
    if ($Profile -eq "wan") { $Rounds = 3 } else { $Rounds = 5 }
}
if ($NetLabel -eq "") {
    switch ($Profile) {
        "lan"        { $NetLabel = "WiFi_LAN" }
        "lan64"      { $NetLabel = "LAN_Fast_64M" }
        "wan"        { $NetLabel = "Internet_Relay" }
        "structured" { $NetLabel = "WiFi_Structured" }
    }
}
if ($Relay -eq "") {
    if ($Profile -eq "wan") {
        $Relay = "croc.schollz.com:9009"
    } else {
        $Relay = "127.0.0.1:9009"
        $StartLocalRelay = $true
    }
}

$relayProc = $null
if ($StartLocalRelay) {
    Write-Host "[RELAY] Khởi chạy croc relay cục bộ trên cổng 9009..9013 (join-limit-window=1s)..." -ForegroundColor Cyan
    $relayProc = Start-Process -FilePath $OrigBin `
        -ArgumentList "relay", "--ports", "9009,9010,9011,9012,9013", "--join-limit-window", "1s", "--max-rooms-open", "1000" `
        -PassThru -WindowStyle Minimized
    Start-Sleep -Seconds 1
    $Relay = "127.0.0.1:9009"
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

if ($StartIndex -le 1 -or -not (Test-Path $HashLog)) {
    "session,round,config,dataset,filename,recv_bytes,sha256,net_label" | Out-File -FilePath $HashLog -Encoding UTF8
}

function Clear-AdaptEnv {
    foreach ($k in @("CROC_ADAPT","CROC_ADAPT_T1","CROC_ADAPT_T2","CROC_ADAPT_T3","CROC_ADAPT_XFORM","CROC_ADAPT_BW","CROC_ADAPT_FORCE","CROC_ADAPT_LOG","CROC_ADAPT_LOG_FILE","CROC_SECRET")) {
        Remove-Item "Env:$k" -ErrorAction SilentlyContinue
    }
}

try {
    $total = $datasets.Count * $Rounds * $configs.Count
    $idx = 0
    Write-Host "=== MÁY B (RECEIVER) SẴN SÀNG | Profile=$Profile | Relay=$Relay | Rounds=$Rounds | Start=$StartIndex/$total ===" -ForegroundColor Green
    Write-Host "Sang MÁY A chạy realnet_send.ps1 với cùng: -Profile $Profile -SessionTag '$SessionTag' -Rounds $Rounds -StartIndex $StartIndex" -ForegroundColor Yellow

    foreach ($ds in $datasets) {
        for ($r = 1; $r -le $Rounds; $r++) {
            foreach ($cfg in $configs) {
                $idx++
                if ($idx -lt $StartIndex) { continue }

                $room = "$SessionTag-$($ds.Name)-$($cfg.Name)-r$r"
                Clear-AdaptEnv
                foreach ($kv in $cfg.Env.GetEnumerator()) {
                    Set-Item -Path "Env:$($kv.Key)" -Value $kv.Value
                }
                $env:CROC_SECRET = $room

                $targetFile = Join-Path $OutDir $ds.File
                if (Test-Path $targetFile) { Remove-Item $targetFile -Force }

                Write-Host ("[{0}/{1}] Chờ room '{2}' ({3} / {4} / r{5})..." -f $idx, $total, $room, $cfg.Name, $ds.Name, $r)
                & $cfg.Bin --relay $Relay --relay6 "" --yes --overwrite --quiet --out $OutDir
                if ($LASTEXITCODE -ne 0) {
                    throw "Lỗi nhận tại lượt $idx ($room), exit=$LASTEXITCODE. Có thể chạy tiếp từ lượt này bằng: -StartIndex $idx"
                }
                if (-not (Test-Path $targetFile)) {
                    throw "Không thấy file nhận được: $targetFile"
                }

                $fi = Get-Item $targetFile
                $hash = (Get-FileHash -Path $targetFile -Algorithm SHA256).Hash.ToLower()
                Write-Host ("   -> OK ({0} B, sha256={1}...)" -f $fi.Length, $hash.Substring(0, 12)) -ForegroundColor Green

                "$SessionTag,$r,$($cfg.Name),$($ds.Name),$($ds.File),$($fi.Length),$hash,$NetLabel" |
                    Out-File -FilePath $HashLog -Append -Encoding UTF8

                Remove-Item $targetFile -Force
            }
        }
    }
    Write-Host "=== HOÀN TẤT TOÀN BỘ $total LƯỢT NHẬN! Log SHA-256: $HashLog ===" -ForegroundColor Cyan
}
finally {
    Clear-AdaptEnv
    if ($relayProc -ne $null -and -not $relayProc.HasExited) {
        Write-Host "[RELAY] Đang tắt croc relay cục bộ..." -ForegroundColor Cyan
        Stop-Process -Id $relayProc.Id -Force -ErrorAction SilentlyContinue
    }
}
