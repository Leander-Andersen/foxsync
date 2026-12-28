import { releasePubkey } from "./install";
import { HttpError } from "./util";

/**
 * The Windows installer, served as /install.ps1: `irm https://<server>/install.ps1 | iex`.
 *
 * Same trust model as install.sh: the manifest signature is verified against the release key that this Worker injects
 * (the file the agent embeds), and nothing is installed when it cannot be verified. Windows PowerShell 5.1 and .NET
 * Framework have no Ed25519, so the script carries a small verifier (RFC 8032, System.Numerics.BigInteger) compiled with
 * Add-Type; the same C# is exercised by test/node/installps.test.ts when pwsh is available.
 *
 * Written without dollar-brace sequences and backticks so it can live in a raw template literal; PowerShell 5.1 syntax
 * only. Per user, no administrator: %LOCALAPPDATA%\foxsync, the logon task and the Run key are made by the agent itself.
 */
export const ED25519_CSHARP = String.raw`using System;
using System.Numerics;
using System.Security.Cryptography;

public static class FoxEd25519
{
    static readonly BigInteger P = BigInteger.Pow(2, 255) - 19;
    static readonly BigInteger L = BigInteger.Pow(2, 252) + BigInteger.Parse("27742317777372353535851937790883648493");
    static readonly BigInteger D = Mod(-121665 * Inv(121666));
    static readonly BigInteger I = BigInteger.ModPow(2, (P - 1) / 4, P);

    static BigInteger Mod(BigInteger a) { BigInteger r = a % P; return r.Sign < 0 ? r + P : r; }
    static BigInteger Inv(BigInteger a) { return BigInteger.ModPow(Mod(a), P - 2, P); }

    static BigInteger[] Add(BigInteger[] a, BigInteger[] b)
    {
        BigInteger x1 = a[0], y1 = a[1], x2 = b[0], y2 = b[1];
        BigInteger t = Mod(D * x1 * x2 * y1 * y2);
        BigInteger x3 = Mod((x1 * y2 + x2 * y1) * Inv(1 + t));
        BigInteger y3 = Mod((y1 * y2 + x1 * x2) * Inv(1 - t));
        return new BigInteger[] { x3, y3 };
    }

    static BigInteger[] Mul(BigInteger[] pt, BigInteger e)
    {
        BigInteger[] result = new BigInteger[] { BigInteger.Zero, BigInteger.One };
        BigInteger[] addend = pt;
        while (!e.IsZero)
        {
            if (!e.IsEven) result = Add(result, addend);
            addend = Add(addend, addend);
            e = e >> 1;
        }
        return result;
    }

    static BigInteger Le(byte[] b, int offset, int count)
    {
        byte[] t = new byte[count + 1];
        Array.Copy(b, offset, t, 0, count);
        return new BigInteger(t);
    }

    static BigInteger RecoverX(BigInteger y, int sign)
    {
        BigInteger xx = Mod((y * y - 1) * Inv(D * y * y + 1));
        BigInteger x = BigInteger.ModPow(xx, (P + 3) / 8, P);
        if (!Mod(x * x - xx).IsZero) x = Mod(x * I);
        if (!Mod(x * x - xx).IsZero) return BigInteger.MinusOne;
        if (x.IsZero && sign == 1) return BigInteger.MinusOne;
        if ((x.IsEven ? 0 : 1) != sign) x = P - x;
        return x;
    }

    static BigInteger[] Decode(byte[] b, int offset)
    {
        byte[] t = new byte[32];
        Array.Copy(b, offset, t, 0, 32);
        int sign = t[31] >> 7;
        t[31] = (byte)(t[31] & 0x7f);
        BigInteger y = Le(t, 0, 32);
        if (y >= P) return null;
        BigInteger x = RecoverX(y, sign);
        if (x.Sign < 0) return null;
        return new BigInteger[] { x, y };
    }

    public static bool Verify(byte[] publicKey, byte[] message, byte[] signature)
    {
        if (publicKey == null || signature == null || publicKey.Length != 32 || signature.Length != 64) return false;
        BigInteger[] A = Decode(publicKey, 0);
        BigInteger[] R = Decode(signature, 0);
        if (A == null || R == null) return false;
        BigInteger S = Le(signature, 32, 32);
        if (S >= L) return false;
        byte[] input = new byte[64 + message.Length];
        Array.Copy(signature, 0, input, 0, 32);
        Array.Copy(publicKey, 0, input, 32, 32);
        Array.Copy(message, 0, input, 64, message.Length);
        byte[] digest;
        using (SHA512 sha = SHA512.Create()) { digest = sha.ComputeHash(input); }
        BigInteger h = Le(digest, 0, 64) % L;
        BigInteger by = Mod(4 * Inv(5));
        BigInteger[] B = new BigInteger[] { RecoverX(by, 0), by };
        BigInteger[] left = Mul(B, S);
        BigInteger[] right = Add(R, Mul(A, h));
        return left[0] == right[0] && left[1] == right[1];
    }
}
`;

const TEMPLATE = String.raw`# foxsync installer for Windows:  irm @ORIGIN@/install.ps1 | iex
# Installs foxsync for this user only (no administrator) into %LOCALAPPDATA%\foxsync, registers the logon task,
# then opens the GUI that finishes the setup. The program is not code-signed: Windows may show "unknown publisher"
# if you start the downloaded file by hand; this script verifies the release itself (see below).

$Origin = '@ORIGIN@'
# Release signing key (ed25519, PEM), injected by the server from the same file the agent embeds.
$PubKeyPem = @'
@PUBKEY_PEM@
'@
$FileName = 'foxsync-windows-amd64.exe'
$GuiFileName = 'foxsyncw-windows-amd64.exe'

function Say($m) { Write-Host ('foxsync: ' + $m) }
function Fail($m) { throw ('foxsync: error: ' + $m) }

$Ed25519 = @'
@ED25519_CSHARP@
'@

function Get-Bytes($url) {
  $wc = New-Object System.Net.WebClient
  $wc.Headers.Add('User-Agent', 'foxsync-install (windows)')   # the server answers with a release that has Windows programs
  try { return $wc.DownloadData($url) } finally { $wc.Dispose() }
}

function Get-PublicKeyBytes($pem) {
  $b64 = ($pem -replace '-----[A-Z ]+-----', '' -replace '\s', '')
  if ($b64 -eq '') { return $null }
  $der = [Convert]::FromBase64String($b64)
  # SubjectPublicKeyInfo of an Ed25519 key: 12 bytes of header, then the 32-byte key
  if ($der.Length -ne 44) { return $null }
  $key = New-Object byte[] 32
  [Array]::Copy($der, 12, $key, 0, 32)
  return ,$key
}

function Install-Foxsync {
  # Every error stops the installer. Without this PowerShell goes on after a failed command (a failed Add-Type would skip
  # the signature check below and install unverified programs).
  $ErrorActionPreference = 'Stop'
  if ($env:OS -ne 'Windows_NT') { Fail 'this installer is for Windows; on Linux use install.sh' }
  if (-not ([Environment]::Is64BitOperatingSystem)) { Fail 'foxsync has a build for 64-bit Windows only' }
  if (-not $Origin.StartsWith('https://') -and -not $Origin.StartsWith('http://localhost') -and -not $Origin.StartsWith('http://127.0.0.1')) {
    Fail 'refusing to install over an insecure origin'
  }
  [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

  Say 'fetching release manifest'
  try { $manifestBytes = Get-Bytes ($Origin + '/agent/manifest.json') }
  catch { Fail 'could not download the release manifest; refusing to install' }
  try { $sigText = [Text.Encoding]::ASCII.GetString((Get-Bytes ($Origin + '/agent/manifest.json.sig'))).Trim() }
  catch { Fail 'the release signature is missing; refusing to install' }

  # Verify the signature over the exact manifest bytes. Fails closed: nothing is downloaded or installed otherwise.
  $pub = Get-PublicKeyBytes $PubKeyPem
  if ($null -eq $pub) { Fail 'this server has no release signing key configured, so the download cannot be verified; refusing to install' }
  try { $sig = [Convert]::FromBase64String($sigText) } catch { Fail 'the release signature is malformed; refusing to install' }
  # The check must run and return exactly $true; any failure to compile or run it ends the install.
  $verified = $false
  try {
    # Windows PowerShell (.NET Framework) needs System.Numerics named; PowerShell 7 already references it (and
    # forwards the type), where naming it would break the compile
    $addArgs = @{ TypeDefinition = $Ed25519 }
    if ($PSVersionTable.PSEdition -ne 'Core') { $addArgs.ReferencedAssemblies = 'System.Numerics' }
    Add-Type @addArgs
    $verified = [FoxEd25519]::Verify($pub, $manifestBytes, $sig)
  } catch { Fail ('the release signature could not be checked (' + $_.Exception.Message + '); refusing to install') }
  if ($verified -ne $true) { Fail 'the release signature is INVALID; refusing to install' }
  Say 'release signature verified'

  $manifest = [Text.Encoding]::UTF8.GetString($manifestBytes) | ConvertFrom-Json
  $version = [string]$manifest.version
  if ($version -notmatch '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$') { Fail 'bad version in manifest' }
  # two programs from the same signed manifest: foxsync.exe (console, for the command line) and foxsyncw.exe (no
  # console window, used by the logon task, the tray and the Start Menu shortcut)
  $parts = @(
    @{ Release = $FileName; Install = 'foxsync.exe' },
    @{ Release = $GuiFileName; Install = 'foxsyncw.exe' }
  )
  foreach ($p in $parts) {
    $entry = $manifest.files.($p.Release)
    if ($null -eq $entry -or [string]$entry.sha256 -notmatch '^[0-9a-f]{64}$') { Fail ('manifest has no checksum for ' + $p.Release) }
    $p.Want = [string]$entry.sha256
  }

  $tmpDir = Join-Path ([IO.Path]::GetTempPath()) ('foxsync-' + [Guid]::NewGuid().ToString('N'))
  New-Item -ItemType Directory -Path $tmpDir | Out-Null
  try {
    # download and check both before anything is installed
    foreach ($p in $parts) {
      Say ('downloading ' + $p.Release + ' ' + $version)
      $p.Tmp = Join-Path $tmpDir $p.Release
      $wc = New-Object System.Net.WebClient
      try { $wc.DownloadFile($Origin + '/agent/' + $version + '/' + $p.Release, $p.Tmp) } finally { $wc.Dispose() }
      # antivirus software may block or remove the file right after the download: say so instead of a null error
      $h = Get-FileHash -Algorithm SHA256 -LiteralPath $p.Tmp -ErrorAction SilentlyContinue
      if (-not $h) { Fail ('the downloaded ' + $p.Release + ' cannot be read: antivirus software (for example Microsoft Defender) may have blocked or removed it; see Windows Security, Protection history') }
      $got = $h.Hash.ToLowerInvariant()
      if ($got -ne $p.Want) { Fail ('checksum mismatch for ' + $p.Release) }
      $head = New-Object byte[] 2
      $fs = [IO.File]::OpenRead($p.Tmp)
      try { [void]$fs.Read($head, 0, 2) } finally { $fs.Dispose() }
      if ($head[0] -ne 0x4D -or $head[1] -ne 0x5A) { Fail ('the download ' + $p.Release + ' is not a Windows program') }
    }

    $dir = Join-Path $env:LOCALAPPDATA 'foxsync'
    New-Item -ItemType Directory -Force -Path $dir | Out-Null
    foreach ($p in $parts) {
      $target = Join-Path $dir $p.Install
      if (Test-Path -LiteralPath $target) {
        # a running program cannot be overwritten but can be renamed; the new file takes its name
        $prev = $target + '.prev'
        if (Test-Path -LiteralPath $prev) {
          try { Remove-Item -LiteralPath $prev -Force } catch { Move-Item -LiteralPath $prev -Destination ($target + '.old-' + [Guid]::NewGuid().ToString('N')) -Force }
        }
        Move-Item -LiteralPath $target -Destination $prev -Force
      }
      Move-Item -LiteralPath $p.Tmp -Destination $target -Force
      Say ('installed ' + $target)
    }
    $exe = Join-Path $dir 'foxsync.exe'
  } finally {
    Remove-Item -LiteralPath $tmpDir -Recurse -Force -ErrorAction SilentlyContinue
  }

  # the command line: add the folder to this user's PATH. The value is edited in place with its registry type kept
  # (an expandable string stays expandable, so %USERPROFILE% and friends in it are not frozen).
  try {
    $envKey = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true)
    $cur = [string]$envKey.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
    try { $kind = $envKey.GetValueKind('Path') } catch { }
    $have = @($cur.Split(';') | Where-Object { $_ -ne '' -and [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') -ieq $dir.TrimEnd('\') })
    if ($have.Count -eq 0) {
      $envKey.SetValue('Path', ($cur.TrimEnd(';') + ';' + $dir).TrimStart(';'), $kind)
      Say 'added the foxsync folder to your PATH (open a new terminal to use it)'
      try {
        Add-Type -Namespace FoxNative -Name Env -MemberDefinition '[DllImport("user32.dll", SetLastError=true, CharSet=CharSet.Auto)] public static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, string lParam, uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);'
        $r = [UIntPtr]::Zero
        [void][FoxNative.Env]::SendMessageTimeout([IntPtr]0xffff, 0x1A, [UIntPtr]::Zero, 'Environment', 2, 5000, [ref]$r)
      } catch { }
    }
    $envKey.Close()
  } catch { Say 'could not add the foxsync folder to your PATH; run foxsync by its full path or add the folder yourself' }

  # the logon task and the tray's Run key (both start foxsyncw.exe); a failure here is reported, not fatal
  try {
    & $exe install-service
    if ($LASTEXITCODE -ne 0) { Say "could not install the background task now; foxsync tries again by itself once it runs (or run 'foxsync install-service')" }
    & $exe install-desktop | Out-Null
    if ($LASTEXITCODE -ne 0) { Say "could not set up the tray icon at login now; foxsync tries again by itself (or run 'foxsync install-desktop')" }
  } catch { Say ('could not set up the background task and tray now (' + $_.Exception.Message + '); foxsync tries again by itself once it runs') }
  $gui = Join-Path $dir 'foxsyncw.exe'
  if (-not (Test-Path -LiteralPath $gui)) { $gui = $exe }

  # Start Menu shortcut (opens the GUI)
  try {
    $shell = New-Object -ComObject WScript.Shell
    $lnk = $shell.CreateShortcut((Join-Path ([Environment]::GetFolderPath('Programs')) 'foxsync.lnk'))
    $lnk.TargetPath = $gui
    $lnk.Arguments = 'gui'
    $lnk.WorkingDirectory = $dir
    $lnk.Save()
  } catch { Say 'could not create the Start Menu shortcut; open foxsync with: foxsync gui' }

  if ($env:FOXSYNC_NO_GUI -or $env:FOXSYNC_NO_BROWSER) {
    Say 'installed; to finish the setup run: foxsync gui'
  } else {
    try {
      Start-Process -FilePath $gui -ArgumentList 'tray' -WindowStyle Hidden
      Say 'installed; opening foxsync to finish the setup'
      & $exe gui --server $Origin
      if ($LASTEXITCODE -ne 0) { Say ('could not start the GUI; run: foxsync gui --server ' + $Origin) }
    } catch { Say ('installed, but the GUI did not start (' + $_.Exception.Message + '); run: foxsync gui --server ' + $Origin) }
  }
  Say 'done'
}

Install-Foxsync
`;

const SAFE_ORIGIN = /^https?:\/\/[A-Za-z0-9.\-]+(:[0-9]{1,5})?$/;

export function installPowerShell(requestUrl: string, pubkey: string = releasePubkey(), csharp: string = ED25519_CSHARP): Response {
  const origin = new URL(requestUrl).origin;
  if (!SAFE_ORIGIN.test(origin)) throw new HttpError(400, "invalid_origin");
  // PEM_RE (base64 and newlines only) guarantees the key cannot break out of the here-string
  const key = releasePubkey(pubkey);
  // the C# and the origin and key are substituted in one pass, so none of them can inject another placeholder
  const body = TEMPLATE.replace(/@(ORIGIN|PUBKEY_PEM|ED25519_CSHARP)@/g, (_m, k: string) =>
    k === "ORIGIN" ? origin : k === "PUBKEY_PEM" ? key : csharp.trimEnd(),
  );
  return new Response(body, {
    headers: { "content-type": "text/plain; charset=utf-8", "cache-control": "no-cache" },
  });
}
