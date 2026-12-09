param([string]$Zip)
. "$PSScriptRoot\scripts\common.ps1"
$cfgPath = Join-Path $PSScriptRoot 'kene-config.json'
if (-not (Test-Path $cfgPath)) { throw "Once KURULUM.bat calistirilmali." }
$cfg = Get-Content $cfgPath -Raw | ConvertFrom-Json
if (-not $Zip) { $Zip = (Read-Host "Yeni eklenti zip dosyasinin tam yolu").Trim('"') }
if (-not (Test-Path $Zip)) { throw "Dosya yok: $Zip" }
$notes = Read-Host "Bu surumde ne degisti? (bos birakabilirsiniz)"
$ver = Make-Release $cfg (Resolve-Path $Zip).Path $notes
Write-Host "Surum $ver yayinlandi." -ForegroundColor Green
