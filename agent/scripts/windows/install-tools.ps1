#Requires -Version 5.1
<#
Installs the tools needed to build and test foxsync on Windows, from the official download sites.
Every download must carry a valid Authenticode signature; Go and Node are also checked against the published SHA-256.
Run it again at any time: what is already there is skipped.
#>
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
$dl = 'C:\foxsync-test\downloads'
New-Item -ItemType Directory -Force $dl | Out-Null
$GoVersion = '1.27.4'   # keep equal to agent/go.mod

function Get-Checked([string]$Url, [string]$Name, [string]$Signer, [string]$Sha256) {
    $path = Join-Path $dl $Name
    Write-Host "download $Url"
    Invoke-WebRequest -UseBasicParsing -Uri $Url -OutFile $path
    $hash = (Get-FileHash -Algorithm SHA256 -LiteralPath $path).Hash
    if ($Sha256 -and $hash -ine $Sha256) { throw "$Name : SHA-256 $hash does not match the published $Sha256" }
    $sig = Get-AuthenticodeSignature -LiteralPath $path
    if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch $Signer) {
        throw "$Name : signature $($sig.Status), signer $($sig.SignerCertificate.Subject)"
    }
    Write-Host "  verified: $($sig.SignerCertificate.Subject.Split(',')[0])  sha256 $hash$(if($Sha256){' (matches published)'})"
    return $path
}
function Start-Installer([string]$File, [string[]]$Arguments) {
    $p = Start-Process -FilePath $File -ArgumentList $Arguments -Wait -PassThru
    if ($p.ExitCode -eq 3010) { Write-Warning "$File wants a restart (not restarting)" }
    elseif ($p.ExitCode) { throw "$File exit code $($p.ExitCode)" }
}

if (-not (Test-Path 'C:\Program Files\Git\cmd\git.exe')) {
    $rel = Invoke-RestMethod -UseBasicParsing 'https://api.github.com/repos/git-for-windows/git/releases/latest'
    $asset = $rel.assets | Where-Object { $_.name -match '^Git-[\d.]+-64-bit\.exe$' } | Select-Object -First 1
    $sha = if ($asset.digest -like 'sha256:*') { $asset.digest.Substring(7) } else { '' }
    $f = Get-Checked $asset.browser_download_url $asset.name 'Johannes Schindelin|Git for Windows|Open Source Developer' $sha
    Start-Installer $f '/VERYSILENT', '/NORESTART', '/SUPPRESSMSGBOXES', '/SP-'
}

if (-not (Test-Path 'C:\Program Files\Go\bin\go.exe')) {
    $name = "go$GoVersion.windows-amd64.msi"
    $all = Invoke-RestMethod -UseBasicParsing 'https://go.dev/dl/?mode=json&include=all'
    $sha = (($all | Where-Object { $_.version -eq "go$GoVersion" }).files | Where-Object { $_.filename -eq $name }).sha256
    if (-not $sha) { throw "go.dev lists no $name" }
    $f = Get-Checked "https://go.dev/dl/$name" $name 'Google' $sha
    Start-Installer msiexec.exe '/i', $f, '/qn', '/norestart'
}

if (-not (Test-Path 'C:\Program Files\nodejs\node.exe')) {
    $base = 'https://nodejs.org/dist/latest-v24.x'
    $sums = (Invoke-WebRequest -UseBasicParsing "$base/SHASUMS256.txt").Content -split "`n"
    $line = $sums | Where-Object { $_ -match 'node-v24[\d.]+-x64\.msi' } | Select-Object -First 1
    $sha, $name = $line.Trim() -split '\s+'
    $f = Get-Checked "$base/$name" $name 'OpenJS Foundation' $sha
    Start-Installer msiexec.exe '/i', $f, '/qn', '/norestart'
}

if (-not (Test-Path 'C:\Program Files\Python313\python.exe')) {
    $index = (Invoke-WebRequest -UseBasicParsing 'https://www.python.org/ftp/python/').Content
    $versions = [regex]::Matches($index, 'href="(3\.13\.\d+)/"') | ForEach-Object { [version]$_.Groups[1].Value } | Sort-Object -Descending
    foreach ($v in $versions) {
        $name = "python-$v-amd64.exe"
        try { Invoke-WebRequest -UseBasicParsing -Method Head "https://www.python.org/ftp/python/$v/$name" | Out-Null } catch { continue }
        $f = Get-Checked "https://www.python.org/ftp/python/$v/$name" $name 'Python Software Foundation' ''
        Start-Installer $f '/quiet', 'InstallAllUsers=1', 'PrependPath=1', 'Include_test=0', 'TargetDir="C:\Program Files\Python313"'
        break
    }
}

# the Worker runtime (workerd) crashes without a current Visual C++ Redistributable
if (-not (Get-ItemProperty 'HKLM:\SOFTWARE\Microsoft\VisualStudio\14.0\VC\Runtimes\x64' -ErrorAction SilentlyContinue).Installed) {
    $f = Get-Checked 'https://aka.ms/vc14/vc_redist.x64.exe' 'vc_redist.x64.exe' 'Microsoft Corporation' ''
    Start-Installer $f '/install', '/quiet', '/norestart'
}

if (-not (Test-Path 'C:\Program Files\Mozilla Firefox\firefox.exe')) {
    $f = Get-Checked 'https://download.mozilla.org/?product=firefox-latest-ssl&os=win64&lang=en-US' 'firefox-setup.exe' 'Mozilla Corporation' ''
    Start-Installer $f '/S'
}
if (-not (Test-Path 'C:\Program Files\Waterfox\waterfox.exe')) {
    Write-Warning 'Waterfox is missing: install it by hand from https://www.waterfox.com'
}

Write-Host ''
Write-Host "git      : $(& 'C:\Program Files\Git\cmd\git.exe' --version)"
Write-Host "go       : $(& 'C:\Program Files\Go\bin\go.exe' version)"
Write-Host "node     : $(& 'C:\Program Files\nodejs\node.exe' --version)"
Write-Host "npm      : $(& 'C:\Program Files\nodejs\npm.cmd' --version)"
Write-Host "python   : $(& 'C:\Program Files\Python313\python.exe' --version)"
foreach ($b in 'C:\Program Files\Mozilla Firefox\firefox.exe', 'C:\Program Files\Waterfox\waterfox.exe') {
    if (Test-Path $b) { Write-Host "browser  : $b $((Get-Item $b).VersionInfo.ProductVersion)" }
}
