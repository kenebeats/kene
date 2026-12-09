# KENE otomatik guncelleme sistemi - TEK SEFERLIK KURULUM
# Sizden sadece: GitHub'a tarayicidan giris + izin onayi.
. "$PSScriptRoot\scripts\common.ps1"
Set-Location $PSScriptRoot

Ensure-Tool 'git' 'Git.Git' 'Git'
Ensure-Tool 'gh'  'GitHub.cli' 'GitHub CLI'

# --- 1) GitHub girisi (tarayici acilir, kodu onaylarsiniz) ---
& gh auth status 2>$null | Out-Null
if ($LASTEXITCODE -ne 0) {
    Write-Host "GitHub girisi: tarayici acilacak, giris yapip izin verin." -ForegroundColor Yellow
    Run 'gh' @('auth','login','--hostname','github.com','--git-protocol','https','--web','--scopes','repo,workflow')
}
$user = (& gh api user --jq .login).Trim()
Write-Host "GitHub kullanicisi: $user" -ForegroundColor Green

# --- 2) Depo adi ve sabit guncelleme adresi (eklenti icindeki alan en fazla 51 karakter) ---
$u = $user.ToLower()
$repo = 'kene'
$url = "https://$u.github.io/$repo/latest.json"
if ($url.Length -gt 51) { $repo = "$u.github.io"; $url = "https://$u.github.io/latest.json" }
if ($url.Length -gt 51) { throw "Kullanici adiniz cok uzun ($url = $($url.Length) karakter). Bana yazin, kisa bir cozum ekleyelim." }
Write-Host "Guncelleme adresi: $url" -ForegroundColor Green

# --- 3) Depoyu olustur ve yukle ---
@("*.zip","!Eklenti-Zip/.keep","kene-config.json") | Set-Content .gitignore
if (-not (Test-Path .git)) { Run 'git' @('init','-b','main') }
if (-not (& git config user.name))  { Run 'git' @('config','user.name',$user) }
if (-not (& git config user.email)) { Run 'git' @('config','user.email',"$user@users.noreply.github.com") }
Run 'git' @('add','-A')
& git commit -m "KENE update system" 2>$null | Out-Null
& gh repo view "$user/$repo" 2>$null | Out-Null
if ($LASTEXITCODE -ne 0) {
    Run 'gh' @('repo','create',"$user/$repo",'--public','--source','.','--remote','origin','--push')
} else {
    if (-not (& git remote)) { Run 'git' @('remote','add','origin',"https://github.com/$user/$repo.git") }
    Run 'git' @('push','-u','origin','main')
}

# --- 4) GitHub Pages (ucretsiz) - kaynak: GitHub Actions ---
& gh api -X POST "repos/$user/$repo/pages" -f build_type=workflow 2>$null | Out-Null
if ($LASTEXITCODE -ne 0) { & gh api -X PUT "repos/$user/$repo/pages" -f build_type=workflow 2>$null | Out-Null }

# --- 5) Ayar dosyalari ---
$cfg = @{ user = $user; repo = $repo; url = $url }
$cfg | ConvertTo-Json | Set-Content (Join-Path $PSScriptRoot 'kene-config.json')
Set-Content -Path (Join-Path $PSScriptRoot 'kene-update.url') -Value $url -NoNewline -Encoding ascii

# --- 6) Eklentideki mevcut zip ile ilk release ---
$zip = Get-ChildItem (Join-Path $PSScriptRoot 'Eklenti-Zip') -Filter *.zip | Sort-Object LastWriteTime -Descending | Select-Object -First 1
if (-not $zip) { throw "Eklenti-Zip klasorunde zip yok." }
$ver = Make-Release ([pscustomobject]$cfg) $zip.FullName "Ilk surum"

Write-Host ""
Write-Host "KURULUM BITTI." -ForegroundColor Green
Write-Host "Musterilere verilecek paket: KENE-Updater.exe + kene-update.url (bu klasorde) + eklenti zip."
Write-Host "Yeni surum cikarmak icin: yeni zip'i YENI-SURUM.bat uzerine surukleyip birakin."
