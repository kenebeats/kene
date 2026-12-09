# Shared helpers (dot-sourced by KURULUM.ps1 / YENI-SURUM.ps1)
$ErrorActionPreference = 'Continue'

function Refresh-Path {
    $env:Path = [Environment]::GetEnvironmentVariable('Path','Machine') + ';' + [Environment]::GetEnvironmentVariable('Path','User')
}

function Ensure-Tool($cmd, $wingetId, $label) {
    if (Get-Command $cmd -ErrorAction SilentlyContinue) { return }
    Write-Host "$label kuruluyor (winget)..." -ForegroundColor Yellow
    winget install --id $wingetId -e --silent --accept-package-agreements --accept-source-agreements | Out-Host
    Refresh-Path
    if (-not (Get-Command $cmd -ErrorAction SilentlyContinue)) {
        throw "$label kurulamadi. Bilgisayari yeniden baslatip scripti tekrar calistirin."
    }
}

function Run($exe, [string[]]$arguments) {
    & $exe @arguments
    if ($LASTEXITCODE -ne 0) { throw "Komut basarisiz: $exe $($arguments -join ' ')" }
}

function Get-VersionFromName($name) {
    if ($name -match 'v(\d+(?:[_.]\d+)+)') { return ($Matches[1] -replace '_','.') }
    return $null
}

function Make-Release($cfg, $zipPath, $notes) {
    $ver = Get-VersionFromName (Split-Path $zipPath -Leaf)
    if (-not $ver) { $ver = Read-Host "Surum numarasi (ornek 1.0.8)" }
    if ($ver -notmatch '^\d+(\.\d+)*$') { throw "Gecersiz surum: $ver" }

    $out = Join-Path $env:TEMP ("KENE_release_" + [guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $out | Out-Null
    $outZip = Join-Path $out (Split-Path $zipPath -Leaf)
    # Puts the update address into the plugin file (needed until the plugin source is changed).
    Run (Join-Path $PSScriptRoot '..\KENE-Updater.exe') @('prep','--zip',$zipPath,'--url',$cfg.url,'--out',$outZip)

    $repo = "$($cfg.user)/$($cfg.repo)"
    if (-not $notes) { $notes = "KENE AtmosRiser v$ver" }
    Run 'gh' @('release','create',"v$ver",$outZip,'--repo',$repo,'--title',"KENE AtmosRiser v$ver",'--notes',$notes)

    Write-Host "Release yayinlandi. GitHub Actions guncelleme dosyasini hazirliyor..." -ForegroundColor Cyan
    $ok = $false
    for ($i = 0; $i -lt 40; $i++) {
        Start-Sleep -Seconds 6
        try {
            $m = Invoke-RestMethod -Uri ($cfg.url + '?t=' + [guid]::NewGuid().ToString('N')) -Headers @{ 'Cache-Control' = 'no-cache' }
            if ($m.version -eq $ver) { $ok = $true; break }
        } catch { }
    }
    if ($ok) {
        Write-Host "TAMAM: latest.json artik surum $ver gosteriyor. Eski surumler guncellemeyi gorecek." -ForegroundColor Green
    } else {
        Write-Host "Uyari: 4 dakika icinde latest.json guncellenmedi. https://github.com/$repo/actions sayfasina bakin." -ForegroundColor Yellow
    }
    return $ver
}
